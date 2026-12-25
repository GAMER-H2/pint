package main

import (
	"fmt"
	"sort"
	"strings"
)

func cmdInstall(names []string) error {
	w, err := load(needIndex | needPop)
	if err != nil {
		return err
	}
	var sel []*Pkg
	for _, n := range names {
		found := w.exact(n)
		var usable []*Pkg
		for _, p := range found {
			if p.Disabled == "" {
				usable = append(usable, p)
			}
		}
		switch {
		case len(usable) == 1:
			sel = append(sel, usable[0])
		case len(usable) > 1:
			p, err := w.compare(n, usable)
			if err != nil {
				return err
			}
			sel = append(sel, p...)
		case len(found) > 0:
			for _, p := range found {
				fail("%s can no longer be installed: %s", p.label(), p.Disabled)
			}
			return errQuiet
		default:
			_, _, bare := splitSpec(n)
			near := w.suggest(bare, 8)
			if len(near) == 0 {
				fail("no package is called %q", n)
				return errQuiet
			}
			say("No package is called %q. Similar names:", n)
			p, err := w.menu(near, "Install one of these instead? (eg: 1, Enter to cancel)")
			if err != nil {
				return err
			}
			sel = append(sel, p...)
		}
	}
	return w.install(sel)
}

// compare lists the sources like search results, best match nearest the prompt,
// with only the facts that differ under each one.
func (w *World) compare(name string, list []*Pkg) ([]*Pkg, error) {
	var sz map[key]Size
	_ = spin("Comparing sources", nil, func() error { sz = sizes(list, nil); return nil })
	say("%s is available from %d sources", clean(name), len(list))

	facts := []fact[*Pkg]{
		{"Type", func(p *Pkg) string {
			switch s := sz[p.key()]; {
			case p.Kind == Cask && p.NeedsPkg:
				return "Mac app or tool, runs an installer"
			case p.Kind == Cask:
				return "Mac app or tool from its developer"
			case s.Source:
				return "command-line, compiled on this Mac"
			}
			return "command-line, prebuilt"
		}},
		{"Download", func(p *Pkg) string {
			if sz[p.key()].Source {
				return "source code"
			}
			return known(sz[p.key()].Download, false)
		}},
		{"On disk", func(p *Pkg) string { return known(sz[p.key()].Installed, sz[p.key()].Estimate) }},
		{"Dependencies", func(p *Pkg) string {
			all, missing := w.closure([]*Pkg{p})
			if all == 0 {
				return "none"
			}
			return fmt.Sprintf("%d, %d to install", all, len(missing))
		}},
		{"Updates", func(p *Pkg) string {
			if p.AutoUpdate {
				return "updates itself"
			}
			return "through pint up"
		}},
		{"Password", func(p *Pkg) string {
			if p.Kind == Port && w.port.sudo || p.NeedsPkg {
				return "needed to install"
			}
			return "not needed"
		}},
		{"License", func(p *Pkg) string {
			if p.License == "" {
				return "not stated"
			}
			return p.License
		}},
	}
	show := differing(facts, list)
	for n := len(list) - 1; n >= 0; n-- {
		w.print(list[n], blue(fmt.Sprint(n+1))+" ")
		printFacts(show, list[n])
	}
	sel, err := ask(fmt.Sprintf("Which one? (1-%d, Enter to cancel)", len(list)), len(list))
	if err != nil {
		return nil, err
	}
	var out []*Pkg
	for _, i := range sel {
		out = append(out, list[i-1])
	}
	return out, nil
}

// fact is one labelled line under a menu entry.
type fact[T any] struct {
	name string
	f    func(T) string
}

// differing keeps the facts that help tell the entries apart.
func differing[T any](facts []fact[T], list []T) (out []fact[T]) {
	for _, r := range facts {
		for _, x := range list[1:] {
			if sameLicense(r.f(x)) != sameLicense(r.f(list[0])) {
				out = append(out, r)
				break
			}
		}
	}
	return
}

func printFacts[T any](facts []fact[T], x T) {
	for _, r := range facts {
		for l, text := range wrap(r.f(x), width()-18) {
			title := r.name
			if l > 0 {
				title = ""
			}
			fmt.Println("    " + pad(dim(title), 13) + " " + text)
		}
	}
}

// sameLicense evens out notation: MacPorts writes GPL-3+ where Homebrew
// writes GPL-3.0-or-later.
func sameLicense(s string) string {
	return strings.NewReplacer("-or-later", "+", "-only", "", ".0", "").Replace(s)
}

func known(n int64, est bool) string {
	if n <= 0 {
		return "unknown"
	}
	if est {
		return "~" + human(n)
	}
	return human(n)
}

func (w *World) dep(of *Pkg, name string) *Pkg {
	kind := of.Kind
	if of.Kind == Cask {
		kind = Brew
	}
	if strings.HasPrefix(name, "cask/") {
		kind, name = Cask, name[5:]
	}
	name = name[strings.LastIndex(name, "/")+1:]
	if p := w.by[key{kind, name}]; p != nil {
		return p
	}
	if kind != Port { // dependency named by alias
		for _, p := range w.pkgs {
			if p.Kind == kind {
				for _, a := range p.Aliases {
					if a == name {
						return p
					}
				}
			}
		}
	}
	return nil
}

// closure counts all runtime dependencies and lists those not yet installed.
func (w *World) closure(roots []*Pkg) (total int, missing []*Pkg) {
	seen := map[key]bool{}
	for _, r := range roots {
		seen[r.key()] = true
	}
	queue := append([]*Pkg{}, roots...)
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, n := range p.Deps {
			d := w.dep(p, n)
			if d == nil || seen[d.key()] {
				continue
			}
			seen[d.key()] = true
			total++
			if w.inst[d.key()] == nil {
				missing = append(missing, d)
			}
			queue = append(queue, d)
		}
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i].Name < missing[j].Name })
	return
}

func (w *World) install(sel []*Pkg) error {
	var want []*Pkg
	seen := map[key]bool{}
	for _, p := range sel {
		if seen[p.key()] {
			continue
		}
		seen[p.key()] = true
		if p.Disabled != "" {
			fail("%s can no longer be installed: %s", p.label(), p.Disabled)
			return errQuiet
		}
		if i := w.inst[p.key()]; i != nil {
			if i.Tap != p.Tap {
				fail("%s is already installed; remove it before installing %s", i.label(), p.label())
				return errQuiet
			}
			if i.Version == p.Version || p.Version == "?" || p.AutoUpdate {
				okay("%s %s is already installed %s", p.label(), green(showVersion(i.Version)), dim("(pint re "+p.Name+" reinstalls it)"))
				continue
			}
		}
		want = append(want, p)
	}
	if len(want) == 0 {
		return nil
	}
	_, deps := w.closure(want)
	all := append(append([]*Pkg{}, want...), deps...)
	var sz map[key]Size
	_ = spin("Checking sizes", nil, func() error { sz = sizes(all, nil); return nil })

	rows := func(list []*Pkg) (out [][]string) {
		for _, p := range list {
			d := known(sz[p.key()].Download, false)
			if sz[p.key()].Source {
				d = "from source"
			}
			out = append(out, []string{p.label(), green(showVersion(p.Version)), d, known(sz[p.key()].Installed, sz[p.key()].Estimate)})
		}
		return
	}
	head := []string{"Package", "Version", "Download", "On disk"}
	heading("Installing")
	table(head, rows(want))
	if len(deps) > 0 {
		heading("Installing dependencies")
		table(head, rows(deps))
	}

	var notes []string
	for _, p := range want {
		if p.Deprecated != "" {
			notes = append(notes, fmt.Sprintf("%s: %s", p.label(), p.Deprecated))
		}
		if p.Untrusted {
			notes = append(notes, fmt.Sprintf("%s comes from a tap you have not trusted, so Homebrew may refuse it. If you trust its author, run: brew trust %s", p.label(), p.Tap))
		}
		for _, k := range []Kind{Brew, Cask, Port} {
			if k != p.Kind && w.inst[key{k, p.Name}] != nil {
				notes = append(notes, fmt.Sprintf("%s is already installed; whichever comes first in your PATH will run", w.inst[key{k, p.Name}].label()))
			}
		}
	}
	if len(notes) > 0 {
		heading("Worth knowing")
		for _, n := range notes {
			note(n)
		}
	}
	t := totals{install: len(want), deps: len(deps)}
	for _, p := range all {
		s := sz[p.key()]
		t.add(s)
		if i := w.inst[p.key()]; i != nil {
			t.freed += i.size()
		}
	}
	if !w.summary(t, "Proceed with installation?") {
		return errCancel
	}

	var names []string
	for _, p := range want {
		names = append(names, plain(p.label()))
	}
	err := w.applyInstall(want, deps, sz)
	_ = w.reload(0)
	bad := 0
	fmt.Println()
	for _, p := range want {
		if i := w.inst[p.key()]; i != nil {
			okay("%s %s installed", i.label(), green(showVersion(i.Version)))
		} else {
			bad++
			fmt.Println(red(" ✗") + " " + p.label() + " was not installed")
		}
	}
	record("install", names, err == nil && bad == 0)
	if err != nil {
		return err
	}
	if bad > 0 {
		return errQuiet
	}
	return nil
}

func plain(s string) string { return ansiRe.ReplaceAllString(s, "") }

func note(s string) {
	lines := wrap(s, width()-4)
	for i, l := range lines {
		if i == 0 {
			fmt.Println(yellow(" !") + " " + l)
		} else {
			fmt.Println("   " + l)
		}
	}
}

func (w *World) applyInstall(want, deps []*Pkg, sz map[key]Size) error {
	names, total := map[Kind][]string{}, map[Kind]int64{}
	fetchList := map[Kind][]string{}
	for _, p := range want {
		names[p.Kind] = append(names[p.Kind], p.arg())
	}
	for _, p := range append(append([]*Pkg{}, want...), deps...) {
		fetchList[p.Kind] = append(fetchList[p.Kind], p.arg())
		total[p.Kind] += sz[p.key()].Download
	}
	if len(names[Port]) > 0 {
		if err := needSudo(w.port); err != nil {
			return err
		}
	}
	for _, k := range []Kind{Brew, Cask} {
		if err := w.brew.maybeDownload(k, fetchList[k], total[k]); err != nil {
			return err
		}
	}
	if n := names[Brew]; len(n) > 0 {
		if err := stream(w.brew.cmd(append([]string{"install", "--formula"}, n...)...)); err != nil {
			return err
		}
	}
	if n := names[Cask]; len(n) > 0 {
		if err := stream(w.brew.cmd(append([]string{"install", "--cask"}, n...)...)); err != nil {
			return err
		}
	}
	if n := names[Port]; len(n) > 0 {
		return stream(w.port.root(append([]string{"install"}, n...)...))
	}
	return nil
}

func (h *Homebrew) maybeDownload(k Kind, names []string, total int64) error {
	if h == nil || opt.verbose {
		return nil // brew shows its own progress
	}
	return h.download(k, names, total)
}

type totals struct {
	install, deps, upgrade, remove int
	download, disk                 int64 // disk is what the new versions occupy
	freed                          int64 // old versions and removed packages
	reclaimed                      int64 // caches and leftovers
	unknown, source                int
	estimate                       bool
}

func (t *totals) add(s Size) {
	t.download += s.Download
	t.disk += s.Installed
	t.estimate = t.estimate || s.Estimate
	if s.Source {
		t.source++
	} else if s.Download == 0 {
		t.unknown++
	}
}

// summary prints the bottom line and asks. When space is short, No is the
// default answer.
func (w *World) summary(t totals, q string) bool {
	root := "/"
	if w.brew != nil {
		root = w.brew.prefix
	} else if w.port != nil {
		root = w.port.prefix
	}
	heading("Summary")
	row := func(k, v string) { fmt.Println(" " + pad(k, 16) + " " + v) }
	if t.upgrade > 0 {
		row("Upgrade", bold(plural(t.upgrade, "package", "packages")))
	}
	if t.install+t.deps > 0 {
		s := bold(plural(t.install+t.deps, "package", "packages"))
		if t.deps > 0 && t.install > 0 {
			s += dim(fmt.Sprintf(" (%d requested, %s)", t.install, plural(t.deps, "dependency", "dependencies")))
		}
		row("Install", s)
	}
	if t.remove > 0 {
		row("Remove", bold(plural(t.remove, "package", "packages")))
	}
	if t.remove > 0 {
		row("Frees", human(t.freed))
	}
	approx := ""
	if t.estimate || t.unknown > 0 || t.source > 0 {
		approx = "~"
	}
	if t.install+t.deps+t.upgrade > 0 {
		s := human(t.download)
		if t.unknown > 0 {
			s += yellow(fmt.Sprintf(" + %s of unknown size", plural(t.unknown, "package", "packages")))
		}
		if t.source > 0 {
			s += yellow(fmt.Sprintf(" + source code for %s", plural(t.source, "package", "packages")))
		}
		row("Download", s)
		if t.disk > 0 {
			row("Installed size", approx+human(t.disk))
		} else {
			row("Installed size", "unknown")
		}
	}
	if t.freed > 0 && t.remove == 0 {
		row("Replaces", human(t.freed)+" of old versions")
	}
	if t.reclaimed > 0 {
		row("Clean-up frees", "~"+human(t.reclaimed))
	}
	enough := true
	if free := freeSpace(root); free >= 0 {
		after := free - t.disk + t.freed + t.reclaimed
		if t.reclaimed > 0 {
			approx = "~"
		}
		row("Free space", fmt.Sprintf("%s now → %s after", human(free), bold(approx+human(after))))
		// downloads and new versions sit beside the old ones until the end
		if peak := t.download + t.disk; peak > 0 {
			enough = roomFor(free, peak)
			if enough && t.unknown+t.source > 0 {
				row("Enough room?", green("✓ yes")+yellow(fmt.Sprintf(" for the %s of known size", human(peak))))
			} else if enough {
				row("Enough room?", green("✓ yes")+dim(fmt.Sprintf(" (needs up to %s while working)", human(peak))))
			} else {
				row("Enough room?", red("✗ no")+fmt.Sprintf(", it needs up to %s while working", human(peak)))
			}
		} else if t.install+t.deps+t.upgrade > 0 {
			row("Enough room?", yellow("cannot tell, no sizes are published"))
		}
	}
	if opt.dry {
		say("Dry run, nothing was changed")
		return false
	}
	if opt.yes && !enough {
		fail("not enough free space, so --yes will not go ahead; free some up or answer the question yourself")
		return false
	}
	return confirm(q, enough)
}

// roomFor keeps a small margin, since a completely full disk breaks macOS.
func roomFor(free, peak int64) bool { return free > peak+peak/20+(256<<20) }
