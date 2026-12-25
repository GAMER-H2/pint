package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

func cmdInfo(args []string) error {
	w, err := load(needIndex | needPop)
	if err != nil {
		return err
	}
	bad := false
	first := true
	for _, a := range args {
		found := w.exact(a)
		if len(found) == 0 {
			_ = w.nothing(a)
			bad = true
			continue
		}
		var sz map[key]Size
		_ = spin("Looking up sizes", nil, func() error { sz = sizes(found, nil); return nil })
		for _, p := range found {
			if !first {
				fmt.Println()
			}
			first = false
			w.info(p, sz[p.key()])
		}
	}
	if bad {
		return errQuiet
	}
	return nil
}

func (w *World) info(p *Pkg, s Size) {
	kv("Package", p.label())
	if len(p.Names) > 0 {
		kv("Name", clean(strings.Join(p.Names, ", ")))
	}
	kv("Version", green(showVersion(p.Version)))
	kv("Description", p.Desc)
	kv("Homepage", clean(p.Homepage))
	kv("License", clean(p.License))
	if s.Source {
		kv("Download", "compiled on this Mac from source")
	} else {
		kv("Download", known(s.Download, false))
	}
	i := w.installedAs(p)
	if i != nil {
		kv("On disk", human(i.size()))
	} else {
		kv("On disk", known(s.Installed, s.Estimate))
	}
	var deps []string
	for _, d := range p.Deps {
		mark := ""
		if q := w.dep(p, d); q != nil && w.inst[q.key()] != nil {
			mark = green("✓")
		}
		deps = append(deps, d+mark)
	}
	if len(deps) == 0 {
		deps = []string{"none"}
	}
	kv("Dependencies", strings.Join(deps, "  "))
	if len(p.Exes) > 0 {
		kv("Commands", strings.Join(p.Exes[:min(20, len(p.Exes))], "  "))
	}
	if len(p.Aliases) > 0 {
		kv("Also known as", strings.Join(p.Aliases, ", "))
	}
	if len(p.Variants) > 0 {
		kv("Variants", strings.Join(p.Variants, "  "))
	}
	if n := p.installs(w.pop); n > 0 {
		kv("Popularity", count(n)+" installs in the last 30 days")
	}
	if p.AutoUpdate {
		kv("Updates", "updates itself")
	}
	if i != nil {
		why := "asked for by you"
		if !i.Request {
			why = "as a dependency"
		}
		t := "yes, " + showVersion(i.Version) + ", " + why
		if i.Time > 0 {
			t += ", " + time.Unix(i.Time, 0).Format("2 Jan 2006")
		}
		if i.Held {
			t += ", held"
		}
		kv("Installed", cyan(t))
		if by := w.neededBy(i, nil); len(by) > 0 {
			kv("Needed by", names(by, 12))
		}
	} else {
		kv("Installed", "no")
	}
	if p.Disabled != "" {
		kv("Status", red("disabled "+p.Disabled))
	} else if p.Deprecated != "" {
		kv("Status", yellow(p.Deprecated))
	}
	if p.Untrusted {
		kv("Trust", yellow("this tap is not trusted (brew trust "+p.Tap+")"))
	}
	if p.Caveats != "" {
		kv("Notes", clean(p.Caveats))
	}
}

func cmdList(args []string) error {
	w, err := load(0)
	if err != nil {
		return err
	}
	var list []*Inst
	deps := 0
	for _, i := range w.installedSorted() {
		match := len(args) == 0
		for _, a := range args {
			match = match || strings.Contains(strings.ToLower(i.Name), strings.ToLower(a))
		}
		if !match {
			continue
		}
		if !i.Request && !opt.all && len(args) == 0 {
			deps++
			continue
		}
		list = append(list, i)
	}
	size := map[key]int64{}
	if opt.size {
		_ = spin("Measuring", nil, func() error {
			for _, i := range list {
				size[i.key()] = i.size()
			}
			return nil
		})
		sort.SliceStable(list, func(a, b int) bool { return size[list[a].key()] > size[list[b].key()] })
	}
	var total int64
	for _, i := range list {
		l := i.label() + " " + green(showVersion(i.Version)) + i.Variants
		if opt.size {
			l = pad(human(size[i.key()]), 10) + " " + l
			total += size[i.key()]
		}
		if !i.Request {
			l += dim(" (dependency)")
		}
		if i.Held {
			l += yellow(" (held)")
		}
		fmt.Println(l)
	}
	if outTTY {
		s := plural(len(list), "package", "packages")
		if opt.size {
			s += ", " + human(total)
		}
		if deps > 0 {
			s += fmt.Sprintf(" · %s hidden, show with pint ls -a", plural(deps, "dependency", "dependencies"))
		}
		fmt.Println(dim(s))
	}
	if len(list) == 0 && len(args) > 0 {
		return errQuiet
	}
	return nil
}

func (w *World) one(name string) (*Pkg, error) {
	found := w.exact(name)
	if len(found) == 0 {
		return nil, w.nothing(name)
	}
	for _, p := range found { // the installed one is usually meant
		if w.installedAs(p) != nil {
			return p, nil
		}
	}
	return found[0], nil
}

func cmdDeps(args []string) error {
	w, err := load(needIndex)
	if err != nil {
		return err
	}
	for _, a := range args {
		p, err := w.one(a)
		if err != nil {
			return err
		}
		fmt.Println(p.label() + " " + green(showVersion(p.Version)))
		seen := map[key]bool{p.key(): true}
		var walk func(*Pkg, string)
		walk = func(p *Pkg, indent string) {
			for n, d := range p.Deps {
				branch, next := "├─ ", "│  "
				if n == len(p.Deps)-1 {
					branch, next = "└─ ", "   "
				}
				q := w.dep(p, d)
				if q == nil {
					fmt.Println(dim(indent+branch) + d)
					continue
				}
				l := dim(indent+branch) + q.label()
				if w.inst[q.key()] != nil {
					l += green(" ✓")
				}
				if seen[q.key()] && len(q.Deps) > 0 {
					fmt.Println(l + dim(" (listed above)"))
					continue
				}
				fmt.Println(l)
				seen[q.key()] = true
				walk(q, indent+next)
			}
		}
		walk(p, "")
	}
	return nil
}

func cmdWhy(args []string) error {
	w, err := load(needIndex)
	if err != nil {
		return err
	}
	for _, a := range args {
		found := w.installedMatches(a)
		if len(found) == 0 {
			fail("%s is not installed", clean(a))
			return errQuiet
		}
		for _, i := range found {
			var by []*Inst
			for _, o := range w.neededBy(i, nil) {
				if len(o.Direct) == 0 || slices.Contains(o.Direct, i.Name) {
					by = append(by, o)
				}
			}
			why := "you asked for it"
			if !i.Request {
				why = "it came in as a dependency"
			}
			fmt.Printf("%s %s: %s\n", i.label(), green(showVersion(i.Version)), why)
			if len(by) == 0 {
				fmt.Println("    nothing installed depends on it")
			}
			for _, o := range by {
				tag := ""
				if !o.Request {
					tag = dim(" (dependency)")
				}
				fmt.Println("    " + dim("needed by ") + o.label() + tag)
			}
		}
	}
	return nil
}

func cmdFiles(args []string) error {
	w, err := load(needIndex)
	if err != nil {
		return err
	}
	for _, a := range args {
		found := w.installedMatches(a)
		if len(found) == 0 {
			fail("%s is not installed", clean(a))
			return errQuiet
		}
		for _, i := range found {
			var lines []string
			switch i.Kind {
			case Port:
				b, err := output(w.port.query("contents", i.Name))
				if err != nil {
					return err
				}
				for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
					lines = append(lines, strings.TrimSpace(l))
				}
			case Cask:
				lines = append(append(lines, i.Apps...), i.Paths...)
			default:
				b, err := output(w.brew.cmd("list", "--formula", "--verbose", i.arg()))
				if err != nil {
					return err
				}
				lines = strings.Split(strings.TrimSpace(string(b)), "\n")
			}
			for _, l := range lines {
				fmt.Println(l)
			}
		}
	}
	return nil
}

func cmdOwn(args []string) error {
	w, err := load(needIndex)
	if err != nil {
		return err
	}
	bad := false
	for _, a := range args {
		path := a
		if !strings.Contains(a, "/") {
			if p, err := exec.LookPath(a); err == nil {
				path = p
			}
		}
		path, _ = filepath.Abs(path)
		if i := w.owner(path); i != nil {
			fmt.Printf("%s is owned by %s %s\n", path, i.label(), green(showVersion(i.Version)))
			continue
		}
		var offers []string
		for _, p := range w.pkgs {
			for _, e := range p.Exes {
				if e == filepath.Base(a) && p.Disabled == "" {
					offers = append(offers, p.label())
				}
			}
		}
		_, statErr := os.Lstat(path)
		switch {
		case statErr == nil:
			fmt.Printf("%s was not installed by Homebrew or MacPorts\n", path)
		case len(offers) > 0:
			fmt.Printf("%s is not installed. It comes with %s\n", clean(a), strings.Join(offers[:min(8, len(offers))], ", "))
		default:
			fail("%s does not exist", clean(a))
			bad = true
		}
	}
	if bad {
		return errQuiet
	}
	return nil
}

func (w *World) owner(path string) *Inst {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	if w.brew != nil {
		prefix, _ := filepath.EvalSymlinks(w.brew.prefix)
		for k, dir := range map[Kind]string{Brew: "Cellar", Cask: "Caskroom"} {
			if rel, err := filepath.Rel(filepath.Join(prefix, dir), real); err == nil && !strings.HasPrefix(rel, "..") {
				return w.inst[key{k, strings.SplitN(rel, "/", 2)[0]}]
			}
		}
	}
	for _, i := range w.inst {
		for _, app := range i.Apps {
			if real == app || strings.HasPrefix(real, app+"/") {
				return i
			}
		}
	}
	if w.port != nil && strings.HasPrefix(path, w.port.prefix+"/") {
		b, _ := output(w.port.query("provides", path))
		return w.inst[key{Port, strings.TrimSpace(string(b))}]
	}
	return nil
}

func cmdHold(args []string, on bool) error {
	w, err := load(needIndex)
	if err != nil {
		return err
	}
	st := loadState()
	for _, a := range args {
		found := w.installedMatches(a)
		if len(found) == 0 {
			fail("%s is not installed", clean(a))
			return errQuiet
		}
		for _, i := range found {
			if i.Kind == Port { // MacPorts has no pin, so pint remembers
				if on {
					st.Held["port/"+i.Name] = true
				} else {
					delete(st.Held, "port/"+i.Name)
				}
				st.save()
			} else {
				verb := "unpin"
				if on {
					verb = "pin"
				}
				flag := map[Kind]string{Brew: "--formula", Cask: "--cask"}[i.Kind]
				if i.Held != on {
					if err := quiet(w.brew.cmd(verb, flag, i.arg())); err != nil {
						return err
					}
				}
			}
			if on {
				okay("%s is held at %s", i.label(), green(showVersion(i.Version)))
			} else {
				okay("%s will be upgraded again", i.label())
			}
		}
	}
	return nil
}

func cmdReinstall(args []string) error {
	w, err := load(needIndex)
	if err != nil {
		return err
	}
	var list []*Inst
	for _, a := range args {
		found := w.installedMatches(a)
		if len(found) == 0 {
			fail("%s is not installed, use pint in %s", clean(a), clean(a))
			return errQuiet
		}
		if len(found) > 1 {
			say("%s is installed from %d sources", clean(a), len(found))
			if found, err = w.menuInstalled(found, "Which one should be reinstalled? (eg: 1, Enter to cancel)", true); err != nil {
				return err
			}
		}
		list = append(list, found...)
	}
	var rows [][]string
	var labels []string
	for _, i := range list {
		v := i.Version
		if p := w.by[i.key()]; p != nil && p.Version != "?" {
			v = p.Version
		}
		rows = append(rows, []string{i.label(), green(showVersion(i.Version)), green(showVersion(v))})
		labels = append(labels, plain(i.label()))
	}
	heading("Reinstalling")
	table([]string{"Package", "Installed", "Will install"}, rows)
	if opt.dry {
		say("Dry run, nothing was changed")
		return nil
	}
	if !confirm("Proceed with reinstallation?", true) {
		return errCancel
	}
	for _, i := range list {
		switch i.Kind {
		case Port:
			if err = needSudo(w.port); err == nil {
				err = stream(w.port.root("-n", "upgrade", "--force", i.Name))
			}
		default:
			flag := map[Kind]string{Brew: "--formula", Cask: "--cask"}[i.Kind]
			err = stream(w.brew.cmd("reinstall", flag, i.arg()))
		}
		if err != nil {
			break
		}
	}
	record("reinstall", labels, err == nil)
	if err == nil {
		okay("Done")
	}
	return err
}

func cmdNews() error {
	b, p := findBrew() != nil, findPort() != nil
	var posts []Post
	var errs []string
	_ = spin("Fetching news", nil, func() error { posts, errs = news(b || !p, p); return nil })
	if len(posts) == 0 {
		return fmt.Errorf("could not fetch %s", strings.Join(errs, " or "))
	}
	showPosts(posts[:min(8, len(posts))])
	return nil
}

func cmdHistory() error {
	f, err := os.Open(filepath.Join(stateDir(), "history.jsonl"))
	if err != nil {
		okay("Nothing yet; pint records what it changes from now on")
		return nil
	}
	defer f.Close()
	var all []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 4<<20)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			all = append(all, e)
		}
	}
	if !opt.all && len(all) > 25 {
		all = all[len(all)-25:]
	}
	var rows [][]string
	for _, e := range all {
		state := green("ok")
		if !e.OK {
			state = red("failed")
		}
		rows = append(rows, []string{e.Time.Format("2006-01-02 15:04"), e.Action, state, strings.Join(e.Packages, ", ")})
	}
	table([]string{"When", "Action", "Result", "Packages"}, rows)
	return nil
}

func cmdSources() error {
	w, err := load(needIndex)
	if err != nil {
		return err
	}
	avail, inst := map[string]int{}, map[string]int{}
	for _, p := range w.pkgs {
		avail[p.Kind.String()+p.Tap]++
	}
	for _, i := range w.inst {
		inst[i.Kind.String()+i.Tap]++
	}
	var rows [][]string
	row := func(name, id string, state string) {
		rows = append(rows, []string{name, fmt.Sprint(avail[id]), fmt.Sprint(inst[id]), state})
	}
	if w.brew != nil {
		_, when := w.brew.apiFile()
		age := "lists from " + when.Format("2 Jan 15:04")
		row(yellow("brew"), "brew", age)
		row(purple("cask"), "cask", age)
		trusted := w.brew.trust()
		for _, t := range w.brew.taps() {
			if t == "homebrew/core" || t == "homebrew/cask" {
				continue
			}
			state := green("trusted")
			if !trusted(t, "", Brew) {
				state = yellow("not trusted")
			}
			rows = append(rows, []string{purple(t), fmt.Sprint(avail["brew"+t] + avail["cask"+t]), fmt.Sprint(inst["brew"+t] + inst["cask"+t]), state})
		}
	} else {
		rows = append(rows, []string{"brew", "-", "-", dim("not installed, see https://brew.sh")})
	}
	if w.port != nil {
		row(cyan("port"), "port", "in "+w.port.prefix)
	} else {
		rows = append(rows, []string{cyan("port"), "-", "-", dim("not installed, see macports.org/install.php")})
	}
	table([]string{"Source", "Available", "Installed", "State"}, rows)
	return nil
}

func cmdAudit() error {
	b := findBrew()
	if b == nil {
		return fmt.Errorf("the vulnerability check needs Homebrew")
	}
	var f []finding
	if err := spin("Checking installed formulae against OSV.dev", nil, func() (e error) { f, e = b.scan(nil); return }); err != nil {
		return err
	}
	if len(f) == 0 {
		okay("No known vulnerabilities in the formulae that could be checked")
	}
	for _, x := range f {
		fmt.Printf("%s %s %s\n", label(Brew, "", x.Formula), green(x.Version), yellow(plural(len(x.Vulns), "known vulnerability", "known vulnerabilities")))
		show := len(x.Vulns)
		if !opt.all {
			show = min(3, show)
		}
		for _, v := range x.Vulns[:show] {
			sev := strings.ToLower(v.Severity)
			if sev == "unknown" {
				sev = "unrated"
			}
			fmt.Printf("    %s %s\n", bold(clean(v.ID)), dim(sev))
			for _, l := range wrap(clean(v.Summary), width()-6) {
				fmt.Println("      " + l)
			}
		}
		if rest := len(x.Vulns) - show; rest > 0 {
			fmt.Println(dim(fmt.Sprintf("    … %d more, show with pint audit -a", rest)))
		}
	}
	fmt.Println(dim(" Apps, ports and untrusted taps are not covered by this check"))
	return nil
}

func cmdDoctor() error {
	var bad error
	if b := findBrew(); b != nil {
		say("Homebrew")
		if err := stream(b.cmd("doctor")); err != nil {
			bad = errQuiet
		} else {
			okay("No problems")
		}
	}
	if p := findPort(); p != nil {
		say("MacPorts")
		if err := stream(p.cmd("diagnose", "--quiet")); err != nil {
			bad = errQuiet
		} else {
			okay("No problems")
		}
	}
	return bad
}

// cmdNames feeds shell completion.
func cmdNames(which string) error {
	w, err := load(map[string]int{"all": needIndex}[which])
	if err != nil {
		return err
	}
	set := map[string]bool{}
	if which == "all" {
		for _, p := range w.pkgs {
			set[p.Name] = true
		}
	} else {
		for k := range w.inst {
			set[k.Name] = true
		}
	}
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	for n := range set {
		fmt.Fprintln(out, n)
	}
	return nil
}
