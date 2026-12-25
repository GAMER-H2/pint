package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// installedMatches finds installed packages with exactly this name or alias.
func (w *World) installedMatches(spec string) (out []*Inst) {
	kinds, tap, name := splitSpec(spec)
	ok := func(i *Inst) bool {
		return i != nil && opt.wants(i.Kind) && (len(kinds) == 0 || i.Kind == kinds[0]) && (tap == "" || i.Tap == tap)
	}
	for _, k := range []Kind{Brew, Cask, Port} {
		if i := w.inst[key{k, name}]; ok(i) {
			out = append(out, i)
		}
	}
	if len(out) == 0 {
		for _, p := range w.exact(spec) {
			if i := w.inst[p.key()]; ok(i) {
				out = append(out, i)
			}
		}
	}
	return
}

func (w *World) installedSorted() (out []*Inst) {
	for _, i := range w.inst {
		if opt.wants(i.Kind) {
			out = append(out, i)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Name != out[b].Name {
			return out[a].Name < out[b].Name
		}
		return out[a].Kind < out[b].Kind
	})
	return
}

func (w *World) similarInstalled(want string, n int) (out []*Inst) {
	type h struct {
		i *Inst
		s float64
	}
	var hits []h
	for _, i := range w.installedSorted() {
		s := similar(want, i.Name)
		if p := w.by[i.key()]; p != nil {
			for _, a := range append(append([]string{}, p.Aliases...), p.Names...) {
				s = max(s, similar(want, a)-2)
			}
			for _, e := range p.Exes {
				if e == want {
					s = max(s, 88)
				}
			}
		}
		if i.Request {
			s += min(s, 5)
		}
		if s > 0 {
			hits = append(hits, h{i, s})
		}
	}
	sort.SliceStable(hits, func(a, b int) bool { return hits[a].s > hits[b].s })
	for _, x := range hits[:min(n, len(hits))] {
		out = append(out, x.i)
	}
	return
}

// neededBy lists installed packages that depend on i, apart from skip.
func (w *World) neededBy(i *Inst, skip map[key]bool) (out []*Inst) {
	for _, o := range w.installedSortedAll() {
		if o.key() == i.key() || skip[o.key()] || (o.Kind == Port) != (i.Kind == Port) {
			continue
		}
		deps := o.Deps
		if p := w.by[o.key()]; len(deps) == 0 && p != nil {
			deps = p.Deps
		}
		for _, d := range deps {
			if d == i.Name && i.Kind != Cask || i.Kind == Cask && d == "cask/"+i.Name {
				out = append(out, o)
				break
			}
		}
	}
	return
}

func (w *World) installedSortedAll() []*Inst {
	saved := opt.kinds
	opt.kinds = nil
	defer func() { opt.kinds = saved }()
	return w.installedSorted()
}

// menuInstalled is the removal twin of compare. Facts are only listed when the
// entries are the same package from different sources.
func (w *World) menuInstalled(list []*Inst, q string, sameName bool) ([]*Inst, error) {
	var show []fact[*Inst]
	if sameName {
		show = differing([]fact[*Inst]{
			{"On disk", func(i *Inst) string { return known(i.size(), false) }},
			{"Installed", func(i *Inst) string {
				if i.Time == 0 {
					return "date unknown"
				}
				return time.Unix(i.Time, 0).Format("2 Jan 2006")
			}},
			{"Reason", func(i *Inst) string {
				if i.Request {
					return "asked for by you"
				}
				return "came in as a dependency"
			}},
			{"Needed by", func(i *Inst) string {
				if by := w.neededBy(i, nil); len(by) > 0 {
					return names(by, 4)
				}
				return "nothing"
			}},
		}, list)
	}
	for n := len(list) - 1; n >= 0; n-- {
		i := list[n]
		fmt.Printf("%s %s %s\n", blue(fmt.Sprint(n+1)), i.label(), green(showVersion(i.Version)))
		if p := w.by[i.key()]; p != nil {
			for _, l := range wrap(p.Desc, width()-4) {
				fmt.Println("    " + l)
			}
		}
		printFacts(show, i)
	}
	sel, err := ask(q, len(list))
	if err != nil {
		return nil, err
	}
	var out []*Inst
	for _, n := range sel {
		out = append(out, list[n-1])
	}
	return out, nil
}

func names(list []*Inst, n int) string {
	var s []string
	for _, i := range list[:min(n, len(list))] {
		s = append(s, i.Name)
	}
	t := strings.Join(s, ", ")
	if rest := len(list) - n; rest > 0 {
		t += fmt.Sprintf(" and %d more", rest)
	}
	return t
}

func cmdRemove(args []string) error {
	w, err := load(needIndex)
	if err != nil {
		return err
	}
	var sel []*Inst
	for _, n := range args {
		found := w.installedMatches(n)
		switch len(found) {
		case 1:
			sel = append(sel, found[0])
			continue
		case 0:
			_, _, bare := splitSpec(n)
			near := w.similarInstalled(bare, 8)
			if av := w.exact(n); len(av) > 0 {
				say("%s is available but not installed.", clean(n))
			} else {
				say("Nothing called %q is installed.", clean(n))
			}
			if len(near) == 0 {
				return errQuiet
			}
			fmt.Println("   Installed packages with similar names:")
			p, err := w.menuInstalled(near, "Remove one of these instead? (eg: 1, Enter to cancel)", false)
			if err != nil {
				return err
			}
			sel = append(sel, p...)
		default:
			say("%s is installed from %d sources", clean(n), len(found))
			p, err := w.menuInstalled(found, fmt.Sprintf("Which one should go? (eg: 1, or 1-%d for all, Enter to cancel)", len(found)), true)
			if err != nil {
				return err
			}
			sel = append(sel, p...)
		}
	}
	return w.remove(sel)
}

var portDry = regexp.MustCompile(`For (\S+) @\S+: skipping uninstall`)

// orphansAfter asks the backends what else goes once sel is gone.
func (w *World) orphansAfter(by map[Kind][]string) (out []*Inst) {
	add := func(k Kind, n string) {
		n = n[strings.LastIndex(n, "/")+1:]
		for _, x := range by[k] {
			if x[strings.LastIndex(x, "/")+1:] == n {
				return
			}
		}
		if i := w.inst[key{k, n}]; i != nil {
			out = append(out, i)
		}
	}
	for k, flag := range map[Kind]string{Brew: "--formula", Cask: "--cask"} {
		if len(by[k]) > 0 {
			args := []string{"uninstall", "--dry-run", flag}
			if opt.force {
				args = append(args, "--ignore-dependencies")
			}
			b, _ := output(w.brew.cmd(append(args, by[k]...)...))
			for _, n := range parseAutoremove(string(b)) {
				add(Brew, n)
			}
		}
	}
	if len(by[Port]) > 0 && !opt.force {
		b, _ := output(w.port.cmd(append([]string{"-y", "uninstall", "--follow-dependencies"}, by[Port]...)...))
		for _, m := range portDry.FindAllStringSubmatch(string(b), -1) {
			add(Port, m[1])
		}
	}
	return
}

func (i *Inst) arg() string {
	if i.Tap != "" {
		return i.Tap + "/" + i.Name
	}
	return i.Name
}

func (w *World) remove(sel []*Inst) error {
	picked := map[key]bool{}
	var list []*Inst
	by := map[Kind][]string{}
	for _, i := range sel {
		if !picked[i.key()] {
			picked[i.key()] = true
			list = append(list, i)
			by[i.Kind] = append(by[i.Kind], i.arg())
		}
	}
	blocked := false
	for _, i := range list {
		if need := w.neededBy(i, picked); len(need) > 0 {
			if !opt.force {
				fail("%s is needed by %s", i.label(), names(need, 8))
				blocked = true
			} else {
				note(fmt.Sprintf("%s is needed by %s, which may stop working", i.label(), names(need, 8)))
			}
		}
	}
	if blocked {
		fmt.Println("   Remove those as well, or use --force to remove it anyway.")
		return errQuiet
	}

	var orphans []*Inst
	size := map[key]int64{}
	_ = spin("Working out what can go", nil, func() error {
		orphans = w.orphansAfter(by)
		for _, i := range append(append([]*Inst{}, list...), orphans...) {
			size[i.key()] = i.size()
		}
		return nil
	})
	t := totals{remove: len(list) + len(orphans)}
	rows := func(l []*Inst) (out [][]string) {
		for _, i := range l {
			t.freed += size[i.key()]
			out = append(out, []string{i.label(), green(showVersion(i.Version)), human(size[i.key()])})
		}
		return
	}
	head := []string{"Package", "Version", "On disk"}
	heading("Removing")
	table(head, rows(list))
	if len(orphans) > 0 {
		heading("Removing dependencies nothing else needs")
		table(head, rows(orphans))
	}
	var apps []string
	for _, i := range list {
		apps = append(apps, i.Apps...)
	}
	for _, a := range running(apps) {
		note(strings.TrimSuffix(a[strings.LastIndex(a, "/")+1:], ".app") + " is open and will be closed")
	}
	if opt.purge && len(by[Cask]) > 0 {
		note("--purge also deletes the settings and data these apps saved")
	}
	if !w.summary(t, "Proceed with removal?") {
		return errCancel
	}

	err := w.applyRemove(by)
	_ = w.reload(0)
	fmt.Println()
	left := 0
	var gone []string
	for _, i := range append(list, orphans...) {
		if w.inst[i.key()] == nil {
			okay("%s removed", i.label())
			gone = append(gone, plain(i.label()))
		} else {
			left++
			fmt.Println(red(" ✗") + " " + i.label() + " is still installed")
		}
	}
	record("remove", gone, err == nil && left == 0)
	if err != nil {
		return err
	}
	if left > 0 {
		return errQuiet
	}
	return nil
}

func (w *World) applyRemove(by map[Kind][]string) error {
	if n := by[Port]; len(n) > 0 {
		if err := needSudo(w.port); err != nil {
			return err
		}
		args := []string{"uninstall", "--follow-dependencies"}
		if opt.force {
			args = []string{"-f", "uninstall"}
		}
		if err := stream(w.port.root(append(args, n...)...)); err != nil {
			return err
		}
	}
	for _, k := range []Kind{Cask, Brew} {
		n := by[k]
		if len(n) == 0 {
			continue
		}
		args := []string{"uninstall", map[Kind]string{Brew: "--formula", Cask: "--cask"}[k]}
		if opt.force {
			args = append(args, "--ignore-dependencies")
		}
		if opt.purge && k == Cask {
			args = append(args, "--zap")
		}
		if err := stream(w.brew.cmd(append(args, n...)...)); err != nil {
			return err
		}
	}
	return nil
}
