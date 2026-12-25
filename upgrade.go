package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type Upgrade struct {
	Kind     Kind
	Name     string
	Tap      string
	Old, New string
	Held     bool
	pkg      *Pkg
	inst     *Inst
}

func (u *Upgrade) key() key      { return key{u.Kind, u.Name} }
func (u *Upgrade) label() string { return label(u.Kind, u.Tap, u.Name) }

// refresh updates the real ports tree, which needs root.
func (m *MacPorts) refresh() error {
	err := quiet(m.root("selfupdate"))
	if err == nil {
		_ = os.Remove(m.peekPath())
	}
	return err
}

func (w *World) sync() error {
	usePort := w.port != nil
	refresh := func() error { return w.port.refresh() }
	if opt.unattended {
		// peeking is enough to see whether a password will be needed at all
		usePort = usePort && len(w.port.list("installed")) > 0
		refresh = func() error { return w.port.peek() }
	} else if err := needSudo(w.port); err != nil {
		return err
	}
	say("Synchronizing package lists")
	var e1, e2 error
	err := guard(func() error {
		return spin("Contacting sources", nil, func() error {
			var wg sync.WaitGroup
			if w.brew != nil {
				wg.Add(1)
				go func() { defer wg.Done(); e1 = quiet(w.brew.cmd("update")) }()
			}
			if usePort {
				wg.Add(1)
				go func() { defer wg.Done(); e2 = refresh() }()
			}
			wg.Wait()
			return nil
		})
	})
	if err != nil {
		return err
	}
	show := func(on bool, name string, err error) {
		if on && err == nil {
			okay("%s is up to date", name)
		} else if on {
			warn("%s could not be refreshed, using the lists already here: %v", name, err)
		}
	}
	show(w.brew != nil, "Homebrew", e1)
	show(usePort, "MacPorts", e2)
	return nil
}

// collect returns what to upgrade, what is held, and apps that lag behind but
// update themselves.
func (w *World) collect() (ups, held, selfUp []*Upgrade, err error) {
	var a, all, c []*Upgrade
	var e1, e2, e3 error
	var wg sync.WaitGroup
	if w.brew != nil {
		wg.Add(2)
		go func() { defer wg.Done(); a, e1 = w.brew.outdated(false) }()
		go func() { defer wg.Done(); all, e2 = w.brew.outdated(true) }()
	}
	if w.port != nil {
		wg.Add(1)
		go func() { defer wg.Done(); c, e3 = w.port.outdated() }()
	}
	wg.Wait()
	for _, e := range []error{e1, e2, e3} {
		if e != nil {
			return nil, nil, nil, e
		}
	}
	normal := map[key]bool{}
	for _, u := range a {
		normal[u.key()] = true
	}
	for _, u := range append(all, c...) {
		if !opt.wants(u.Kind) {
			continue
		}
		u.inst = w.inst[u.key()]
		if u.inst != nil && u.Tap == "" {
			u.Tap = u.inst.Tap
		}
		u.pkg = w.by[u.key()]
		switch {
		case u.Held:
			held = append(held, u)
		case u.Kind == Port || normal[u.key()] || opt.greedy:
			ups = append(ups, u)
		case u.New == "latest": // no version to compare
		default:
			selfUp = append(selfUp, u)
		}
	}
	for _, l := range [][]*Upgrade{ups, held, selfUp} {
		sort.Slice(l, func(i, j int) bool {
			if l[i].Kind != l[j].Kind {
				return l[i].Kind < l[j].Kind
			}
			return l[i].Name < l[j].Name
		})
	}
	return
}

// Cleanup is what the full clean-up would remove.
type Cleanup struct {
	orphans  []*Inst
	inactive []string // old versions MacPorts keeps around
	bytes    int64
}

func (w *World) cleanupPlan() (c Cleanup) {
	var wg sync.WaitGroup
	var brewOrphans, portOrphans []string
	var cache int64
	if w.brew != nil {
		wg.Add(2)
		go func() {
			defer wg.Done()
			b, _ := output(w.brew.cmd("autoremove", "--dry-run"))
			brewOrphans = parseAutoremove(string(b))
		}()
		go func() {
			defer wg.Done()
			b, _ := output(w.brew.cmd("cleanup", "--dry-run", "-s", "--prune=all"))
			cache = parseFreed(string(b))
		}()
	}
	if w.port != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			portOrphans = w.port.list("rleaves")
			c.inactive = w.port.list("inactive")
		}()
	}
	wg.Wait()
	c.bytes = cache
	for k, l := range map[Kind][]string{Brew: brewOrphans, Port: portOrphans} {
		for _, n := range l {
			if i := w.inst[key{k, n[strings.LastIndex(n, "/")+1:]}]; i != nil {
				c.orphans = append(c.orphans, i)
				c.bytes += i.size()
			}
		}
	}
	sort.Slice(c.orphans, func(i, j int) bool { return c.orphans[i].Name < c.orphans[j].Name })
	return
}

func (c *Cleanup) empty() bool { return len(c.orphans) == 0 && len(c.inactive) == 0 && c.bytes == 0 }

func (c *Cleanup) show() {
	heading("Cleaning up")
	if len(c.orphans) > 0 {
		var l []string
		for _, i := range c.orphans {
			l = append(l, plain(i.label()))
		}
		kv("Unused deps", strings.Join(l, ", "))
	}
	if len(c.inactive) > 0 {
		kv("Old ports", strings.Join(uniq(c.inactive), ", "))
	}
	kv("Caches", "old versions, downloads and logs")
}

func (w *World) applyCleanup(ports bool) error {
	if w.brew != nil {
		if err := stream(w.brew.cmd("autoremove")); err != nil {
			return err
		}
		if err := tidy("Clearing Homebrew caches", w.brew.cmd("cleanup", "-s", "--prune=all")); err != nil {
			return err
		}
	}
	if w.port != nil && ports {
		if err := needSudo(w.port); err != nil {
			return err
		}
		// port treats an empty selection as an error, so ask first
		for _, set := range []string{"inactive", "rleaves"} {
			if len(w.port.list(set)) > 0 {
				if err := stream(w.port.root("uninstall", set)); err != nil {
					return err
				}
			}
		}
		if err := tidy("Clearing MacPorts caches", w.port.root("reclaim")); err != nil {
			return err
		}
	}
	return nil
}

type Warnings struct {
	posts  []Post
	issues []Issue
	vulns  []string
	errs   []string
}

func (w *World) webWarnings(ups []*Upgrade) (out Warnings) {
	var wg sync.WaitGroup
	var e1, e2 []string
	wg.Add(3)
	go func() {
		defer wg.Done()
		posts, errs := news(w.brew != nil, w.port != nil)
		e1 = errs
		seen := loadState().Seen
		for _, p := range posts {
			if !seen[p.ID] && time.Since(p.When) < 60*24*time.Hour {
				out.posts = append(out.posts, p)
			}
		}
	}()
	go func() { defer wg.Done(); out.issues, e2 = openIssues(ups) }()
	go func() {
		defer wg.Done()
		var l []string
		for _, u := range ups {
			if u.Kind == Brew && u.Tap == "" {
				l = append(l, u.Name)
			}
		}
		if w.brew != nil && len(l) > 0 {
			out.vulns = w.brew.vulns(l)
		}
	}()
	wg.Wait()
	out.errs = append(e1, e2...)
	return
}

type finding struct {
	Formula string `json:"formula"`
	Version string `json:"version"`
	Vulns   []struct {
		ID       string `json:"id"`
		Severity string `json:"severity"`
		Summary  string `json:"summary"`
	} `json:"vulnerabilities"`
}

func (h *Homebrew) scan(names []string) ([]finding, error) {
	b, err := output(h.cmd(append([]string{"vulns", "--json"}, names...)...))
	var v struct {
		Findings []finding `json:"findings"`
	}
	// brew exits non-zero when it finds something; the JSON is what counts
	if e := json.Unmarshal(b, &v); e != nil {
		if err == nil {
			err = e
		}
		return nil, err
	}
	return v.Findings, nil
}

func (h *Homebrew) vulns(names []string) (out []string) {
	f, err := h.scan(names)
	if err != nil {
		return nil // Homebrew before 7 has no scanner
	}
	for _, x := range f {
		if len(x.Vulns) > 0 {
			out = append(out, fmt.Sprintf("%s: your current %s has %s on record, so this upgrade is worth taking",
				label(Brew, "", x.Formula), x.Version, plural(len(x.Vulns), "known vulnerability", "known vulnerabilities")))
		}
	}
	return
}

func cmdUp(args []string) error {
	w, err := load(0)
	if err != nil {
		return err
	}
	if opt.dry {
		say("Dry run, using the package lists already on this Mac")
	} else if err := w.sync(); err != nil {
		return err
	}
	if err := w.reload(needIndex); err != nil {
		return err
	}
	var ups, held, selfUp []*Upgrade
	if err := spin("Looking for upgrades", nil, func() (e error) { ups, held, selfUp, e = w.collect(); return }); err != nil {
		return err
	}
	if len(args) > 0 {
		var some []*Upgrade
		for _, a := range args {
			found := w.installedMatches(a)
			if len(found) == 0 {
				fail("%s is not installed", clean(a))
				return errQuiet
			}
			for _, i := range found {
				hit := false
				for _, u := range append(append([]*Upgrade{}, ups...), selfUp...) {
					if u.key() == i.key() {
						some, hit = append(some, u), true
					}
				}
				for _, u := range held {
					if u.key() == i.key() {
						warn("%s is held at %s, release it with pint unhold %s", u.label(), u.Old, u.Name)
						hit = true
					}
				}
				if !hit {
					okay("%s %s is already the newest version", i.label(), green(showVersion(i.Version)))
				}
			}
		}
		if len(some) == 0 {
			return nil
		}
		ups, held, selfUp = some, nil, nil
	}

	var news, all []*Pkg
	for _, u := range ups {
		if u.pkg == nil {
			u.pkg = &Pkg{Kind: u.Kind, Name: u.Name, Tap: u.Tap, Version: u.New}
		}
		if u.Kind == Port && u.inst != nil {
			u.pkg.Chosen = u.inst.Variants
		}
		all = append(all, u.pkg)
	}
	_, news = w.closure(all)
	var sz map[key]Size
	var clean Cleanup
	var web Warnings
	old := map[key]int64{}
	_ = spin("Checking sizes, news and known problems", nil, func() error {
		var wg sync.WaitGroup
		wg.Add(3)
		go func() { defer wg.Done(); sz = sizes(append(append([]*Pkg{}, all...), news...), nil) }()
		go func() { defer wg.Done(); web = w.webWarnings(ups) }()
		go func() {
			defer wg.Done()
			for _, u := range ups {
				if u.inst != nil {
					old[u.key()] = u.inst.size()
				}
			}
			if !opt.noClean && len(args) == 0 {
				clean = w.cleanupPlan()
			}
		}()
		wg.Wait()
		return nil
	})

	t := totals{upgrade: len(ups), deps: len(news), reclaimed: clean.bytes}
	if len(ups) > 0 {
		var rows [][]string
		for _, u := range ups {
			s := sz[u.key()]
			if s.Estimate && old[u.key()] > 0 {
				s.Installed = old[u.key()] // the old copy is the best guide
			}
			t.add(s)
			t.freed += old[u.key()]
			d := known(s.Download, false)
			if s.Source {
				d = "from source"
			}
			rows = append(rows, []string{u.label(), red(showVersion(u.Old)), green(showVersion(u.New)), d})
		}
		heading("Upgrading")
		table([]string{"Package", "Old version", "New version", "Download"}, rows)
	}
	if len(news) > 0 {
		var rows [][]string
		for _, p := range news {
			t.add(sz[p.key()])
			rows = append(rows, []string{p.label(), green(showVersion(p.Version)), known(sz[p.key()].Download, false)})
		}
		heading("New dependencies")
		table([]string{"Package", "Version", "Download"}, rows)
	}
	if len(held) > 0 {
		var rows [][]string
		for _, u := range held {
			rows = append(rows, []string{u.label(), u.Old, dim(showVersion(u.New)), dim("pint unhold " + u.Name)})
		}
		heading("Held back")
		table([]string{"Package", "Staying at", "Available", "Release with"}, rows)
	}
	w.showWarnings(ups, selfUp, web, len(args) == 0)
	if !clean.empty() {
		clean.show()
	}

	if len(ups) == 0 && clean.empty() {
		okay("Everything is up to date")
		w.markSeen(web.posts)
		return nil
	}
	q := "Proceed with upgrade?"
	if len(ups) == 0 {
		okay("Every package is up to date")
		q = "Proceed with clean-up?"
	}
	ok := w.summary(t, q)
	w.markSeen(web.posts)
	if !ok {
		return errCancel
	}
	if err := w.applyUpgrade(ups, news, sz); err != nil {
		w.report(ups)
		if len(clean.orphans) > 0 || clean.bytes > 0 {
			warn("Clean-up was skipped because the upgrade did not finish")
		}
		return err
	}
	if !clean.empty() || len(ups) > 0 && !opt.noClean {
		say("Cleaning up")
		// unattended, ports alone are not worth a password prompt
		ports := !opt.unattended || slices.ContainsFunc(ups, func(u *Upgrade) bool { return u.Kind == Port })
		if err := w.applyCleanup(ports); err != nil {
			w.report(ups)
			return fmt.Errorf("clean-up did not finish: %w", err)
		}
	}
	if !w.report(ups) {
		return errQuiet
	}
	root := "/"
	if w.brew != nil {
		root = w.brew.prefix
	}
	okay("Done, %s free", human(freeSpace(root)))
	return nil
}

func (w *World) markSeen(posts []Post) {
	if opt.dry || !outTTY || len(posts) == 0 {
		return
	}
	s := loadState()
	for _, p := range posts {
		s.Seen[p.ID] = true
	}
	s.save()
}

func (w *World) report(ups []*Upgrade) bool {
	if len(ups) == 0 {
		return true
	}
	_ = w.reload(0)
	fmt.Println()
	good := true
	var done []string
	for _, u := range ups {
		if i := w.inst[u.key()]; i != nil && (i.Version != u.Old || u.Old == u.New) {
			okay("%s %s → %s", u.label(), red(showVersion(u.Old)), green(showVersion(i.Version)))
			done = append(done, plain(u.label())+" "+showVersion(u.Old)+" → "+showVersion(i.Version))
		} else {
			good = false
			fmt.Println(red(" ✗") + " " + u.label() + " was not upgraded")
		}
	}
	record("upgrade", done, good)
	return good
}

func (w *World) showWarnings(ups, selfUp []*Upgrade, web Warnings, full bool) {
	var l []string
	for _, u := range ups {
		if a, b, yes := majorJump(u.Old, u.New); yes {
			l = append(l, fmt.Sprintf("%s: major version change, %s → %s. Check its release notes: %s", u.label(), a, b, u.pkg.Homepage))
		}
		if u.pkg.Deprecated != "" {
			l = append(l, fmt.Sprintf("%s: %s", u.label(), u.pkg.Deprecated))
		}
		if u.inst != nil {
			for _, a := range running(u.inst.Apps) {
				l = append(l, fmt.Sprintf("%s: %s is open and may be closed, save your work first", u.label(), strings.TrimSuffix(a[strings.LastIndex(a, "/")+1:], ".app")))
			}
		}
	}
	l = append(l, web.vulns...)
	for _, i := range web.issues {
		l = append(l, fmt.Sprintf("%s: open problem report “%s” %s", bold(i.Name), i.Title, i.Link))
	}
	if full {
		var dead []string
		for _, i := range w.installedSorted() {
			if p := w.by[i.key()]; p != nil && i.Request && p.Disabled != "" && i.Tap == p.Tap {
				dead = append(dead, i.Name)
			}
		}
		if len(dead) > 0 {
			l = append(l, "Disabled by Homebrew or MacPorts, so they get no more upgrades: "+strings.Join(dead, ", "))
		}
		if len(selfUp) > 0 {
			var n []string
			for _, u := range selfUp {
				n = append(n, u.Name)
			}
			l = append(l, fmt.Sprintf("%s left to update on their own, though Homebrew has newer versions: %s. Include them with pint up --greedy", plural(len(selfUp), "app is", "apps are"), strings.Join(n, ", ")))
		}
	}
	if len(web.errs) > 0 {
		l = append(l, "Could not check: "+strings.Join(web.errs, ", "))
	}
	if len(l) > 0 {
		heading("Before you upgrade")
		for _, s := range l {
			note(s)
		}
	}
	if len(web.posts) > 0 {
		heading("News since you last looked")
		showPosts(web.posts[:min(3, len(web.posts))])
	}
}

func showPosts(posts []Post) {
	for n, p := range posts {
		if n > 0 {
			fmt.Println()
		}
		fmt.Printf(" %s %s %s\n", cyan(p.From), bold(p.Title), dim(p.When.Format("2 Jan 2006")))
		for _, l := range wrap(p.Text, width()-4) {
			fmt.Println("   " + l)
		}
		fmt.Println("   " + blue(p.Link))
	}
}

func (w *World) applyUpgrade(ups []*Upgrade, deps []*Pkg, sz map[key]Size) error {
	names, fetchList, total := map[Kind][]string{}, map[Kind][]string{}, map[Kind]int64{}
	for _, u := range ups {
		names[u.Kind] = append(names[u.Kind], u.pkg.arg())
		fetchList[u.Kind] = append(fetchList[u.Kind], u.pkg.arg())
		total[u.Kind] += sz[u.key()].Download
	}
	for _, p := range deps {
		fetchList[p.Kind] = append(fetchList[p.Kind], p.arg())
		total[p.Kind] += sz[p.key()].Download
	}
	for _, k := range []Kind{Brew, Cask} {
		if err := w.brew.maybeDownload(k, fetchList[k], total[k]); err != nil {
			return err
		}
	}
	var first error
	keep := func(err error) bool {
		if first == nil {
			first = err
		}
		return err != errCancel
	}
	// one source failing should not stop the others
	if n := names[Port]; len(n) > 0 {
		say("Upgrading ports")
		err := needSudo(w.port)
		if err == nil && opt.unattended {
			err = w.port.refresh()
		}
		if err == nil {
			err = stream(w.port.root(append([]string{"upgrade"}, n...)...))
		}
		if !keep(err) {
			return err
		}
	}
	for _, k := range []Kind{Brew, Cask} {
		if n := names[k]; len(n) > 0 {
			say("Upgrading %s", map[Kind]string{Brew: "formulae", Cask: "apps"}[k])
			flag := map[Kind]string{Brew: "--formula", Cask: "--cask"}[k]
			if err := stream(w.brew.cmd(append([]string{"upgrade", flag}, n...)...)); !keep(err) {
				return err
			}
		}
	}
	return first
}

func cmdOutdated() error {
	w, err := load(0)
	if err != nil {
		return err
	}
	return w.printOutdated(nil)
}

func cmdClean(orphansOnly bool) error {
	w, err := load(0)
	if err != nil {
		return err
	}
	var c Cleanup
	_ = spin("Looking for leftovers", nil, func() error { c = w.cleanupPlan(); return nil })
	if orphansOnly {
		if len(c.orphans) == 0 {
			okay("No unused dependencies")
			return nil
		}
		by := map[Kind][]string{}
		var rows [][]string
		t := totals{remove: len(c.orphans)}
		for _, i := range c.orphans {
			by[i.Kind] = append(by[i.Kind], i.arg())
			t.freed += i.size()
			rows = append(rows, []string{i.label(), green(showVersion(i.Version)), human(i.size())})
		}
		heading("Removing dependencies nothing needs")
		table([]string{"Package", "Version", "On disk"}, rows)
		if !w.summary(t, "Proceed with removal?") {
			return errCancel
		}
		if len(by[Brew]) > 0 {
			if err := stream(w.brew.cmd("autoremove")); err != nil {
				return err
			}
		}
		if len(by[Port]) > 0 {
			if err := needSudo(w.port); err != nil {
				return err
			}
			return stream(w.port.root("uninstall", "rleaves"))
		}
		return nil
	}
	if c.empty() {
		okay("Nothing to clean up")
		return nil
	}
	c.show()
	if !w.summary(totals{reclaimed: c.bytes}, "Proceed with clean-up?") {
		return errCancel
	}
	if err := w.applyCleanup(true); err != nil {
		return err
	}
	okay("Clean")
	return nil
}
