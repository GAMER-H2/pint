package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
)

// World is everything pint knows: available and installed packages.
type World struct {
	brew *Homebrew
	port *MacPorts
	pkgs []*Pkg
	by   map[key]*Pkg
	inst map[key]*Inst
	pop  map[string]int
	errs []error
}

const (
	needIndex = 1 << iota
	needPop
)

func load(need int) (*World, error) {
	w := &World{brew: findBrew(), port: findPort(), by: map[key]*Pkg{}, inst: map[key]*Inst{}}
	if w.brew == nil && w.port == nil {
		return nil, fmt.Errorf("neither Homebrew nor MacPorts is installed\n       Homebrew: https://brew.sh   MacPorts: https://www.macports.org/install.php")
	}
	return w, w.reload(need)
}

func (w *World) reload(need int) error {
	var wg sync.WaitGroup
	var bp, pp []*Pkg
	var bi, pi []*Inst
	var e1, e2, e3 error
	run := func(on bool, f func()) {
		if on {
			wg.Add(1)
			go func() { defer wg.Done(); f() }()
		}
	}
	// the spinner in packages() must not fight other output, so brew's index
	// is the only task that may print
	run(w.brew != nil && need&needIndex != 0, func() { bp, e1 = w.brew.packages() })
	run(w.port != nil && need&needIndex != 0, func() { pp, e2 = w.port.packages() })
	run(w.brew != nil, func() { bi = w.brew.installed() })
	run(w.port != nil, func() { pi, e3 = w.port.installed() })
	run(need&needPop != 0 && w.brew != nil, func() { w.pop = popularity() })
	wg.Wait()
	w.errs = nil
	for _, e := range []error{e1, e2, e3} {
		if e != nil {
			w.errs = append(w.errs, e)
		}
	}
	w.pkgs = append(bp, pp...)
	clear(w.by)
	clear(w.inst)
	for _, p := range w.pkgs {
		// official packages win over a tap that reuses the name
		if o := w.by[p.key()]; o == nil || o.Tap != "" && p.Tap == "" {
			w.by[p.key()] = p
		}
	}
	for _, i := range append(bi, pi...) {
		w.inst[i.key()] = i
		// prefer the definition from the tap it was installed from
		if i.Tap != "" {
			for _, p := range w.pkgs {
				if p.key() == i.key() && p.Tap == i.Tap {
					w.by[i.key()] = p
				}
			}
		}
	}
	if len(w.errs) > 0 && len(w.pkgs) == 0 && need&needIndex != 0 {
		return w.errs[0]
	}
	for _, e := range w.errs {
		warn("%v", e)
	}
	return nil
}

func (w *World) installedAs(p *Pkg) *Inst {
	i := w.inst[p.key()]
	if i == nil || i.Tap != p.Tap {
		return nil
	}
	return i
}

type hit struct {
	p     *Pkg
	score float64
}

func score(p *Pkg, terms []string) float64 {
	total := 0.0
	name, desc := strings.ToLower(p.Name), strings.ToLower(p.Desc)
	for _, t := range terms {
		best := 0.0
		up := func(v float64) { best = max(best, v) }
		switch {
		case name == t:
			up(1000)
		case strings.HasPrefix(name, t+"@") || strings.HasPrefix(name, t+"-"):
			up(480)
		case strings.HasPrefix(name, t):
			up(420)
		case hasWord(name, t):
			up(380)
		case strings.Contains(name, t):
			up(260)
		}
		for _, a := range p.Aliases {
			if strings.EqualFold(a, t) {
				up(900)
			}
		}
		for _, n := range p.Names {
			n = strings.ToLower(n)
			if n == t {
				up(850)
			} else if strings.Contains(n, t) {
				up(300)
			}
		}
		for _, e := range p.Exes {
			if e == t {
				up(600)
			}
		}
		if hasWord(desc, t) {
			up(120)
		} else if strings.Contains(desc, t) {
			up(50)
		}
		if best == 0 {
			return 0
		}
		total += best
	}
	return total / float64(len(terms))
}

func hasWord(s, w string) bool {
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '#')
	}) {
		if f == w {
			return true
		}
	}
	return false
}

// search ranks best match first.
func (w *World) search(terms []string) []*Pkg {
	low := make([]string, len(terms))
	for i, t := range terms {
		low[i] = strings.ToLower(t)
	}
	// "visual studio code" should find visual-studio-code as an exact match
	joined := strings.Join(low, "-")
	var hits []hit
	for _, p := range w.pkgs {
		if !opt.wants(p.Kind) {
			continue
		}
		s := score(p, low)
		if len(low) > 1 && strings.EqualFold(p.Name, joined) {
			s = 1000
		}
		if s == 0 {
			continue
		}
		s += 25 * math.Log10(1+float64(p.installs(w.pop)))
		if w.installedAs(p) != nil {
			s += 15
		}
		if p.Disabled != "" {
			s -= 250
		} else if p.Deprecated != "" {
			s -= 40
		}
		hits = append(hits, hit{p, s})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if len(a.p.Name) != len(b.p.Name) {
			return len(a.p.Name) < len(b.p.Name)
		}
		if a.p.Name != b.p.Name {
			return a.p.Name < b.p.Name
		}
		return a.p.Kind < b.p.Kind
	})
	out := make([]*Pkg, len(hits))
	for i, h := range hits {
		out[i] = h.p
	}
	return out
}

func (w *World) print(p *Pkg, num string) {
	l := num + p.label() + " " + green(showVersion(p.Version))
	if n := p.installs(w.pop); n > 0 {
		l += " " + dim("[+"+count(n)+"]")
	}
	if i := w.installedAs(p); i != nil {
		tag := "(Installed)"
		if i.Version != p.Version && p.Version != "?" {
			tag = "(Installed: " + showVersion(i.Version) + ")"
		}
		l += " " + cyan(tag)
	}
	if p.Disabled != "" {
		l += " " + red("(Disabled)")
	} else if p.Deprecated != "" {
		l += " " + yellow("(Deprecated)")
	}
	if p.Untrusted {
		l += " " + yellow("(Untrusted tap)")
	}
	fmt.Println(l)
	desc := p.Desc
	if desc == "" {
		desc = strings.Join(p.Names, ", ")
	}
	for _, d := range wrap(desc, width()-4) {
		fmt.Println("    " + d)
	}
}

// showVersion drops the build token casks append after a comma.
func showVersion(v string) string {
	v, _, _ = strings.Cut(v, ",")
	return clean(v)
}

// menu lists packages numbered so that 1, the best, sits next to the prompt.
func (w *World) menu(list []*Pkg, q string) ([]*Pkg, error) {
	digits := len(fmt.Sprint(len(list)))
	for i := len(list) - 1; i >= 0; i-- {
		w.print(list[i], blue(fmt.Sprintf("%*d", digits, i+1))+" ")
	}
	sel, err := ask(q, len(list))
	if err != nil {
		return nil, err
	}
	var out []*Pkg
	for _, n := range sel {
		out = append(out, list[n-1])
	}
	return out, nil
}

// distance is Damerau-Levenshtein, which counts a swapped pair as one typo.
func distance(a, b string) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+c)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}

// similar rates how likely name is what the user meant by want.
func similar(want, name string) float64 {
	a, b := strings.ToLower(want), strings.ToLower(name)
	if a == b {
		return 100
	}
	allowed := max(1, len(a)/4)
	if diff := len(a) - len(b); diff <= allowed && -diff <= allowed {
		if d := distance(a, b); d <= allowed {
			return 90 - 12*float64(d)
		}
	}
	if len(a) >= 3 && len(b) >= 3 && (strings.HasPrefix(b, a) || strings.HasPrefix(a, b)) {
		return 60 - math.Min(20, math.Abs(float64(len(a)-len(b))))
	}
	if len(a) >= 3 && strings.Contains(b, a) {
		return 45 - math.Min(20, float64(len(b)-len(a)))
	}
	return 0
}

func (w *World) suggest(want string, n int) []*Pkg {
	var hits []hit
	for _, p := range w.pkgs {
		if !opt.wants(p.Kind) || p.Disabled != "" {
			continue
		}
		s := similar(want, p.Name)
		for _, a := range append(append([]string{}, p.Aliases...), p.Names...) {
			s = max(s, similar(want, a)-2)
		}
		for _, e := range p.Exes {
			if e == want {
				s = max(s, 88)
			}
		}
		if s > 0 {
			s += 4 * math.Log10(1+float64(p.installs(w.pop)))
			hits = append(hits, hit{p, s})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].p.Name < hits[j].p.Name
	})
	var out []*Pkg
	for _, h := range hits[:min(n, len(hits))] {
		out = append(out, h.p)
	}
	return out
}

// exact finds every source offering precisely this package.
func (w *World) exact(spec string) (out []*Pkg) {
	kinds, tap, name := splitSpec(spec)
	find := func(match func(*Pkg) bool) {
		for _, p := range w.pkgs {
			if opt.wants(p.Kind) && (len(kinds) == 0 || p.Kind == kinds[0]) && (tap == "" || p.Tap == tap) && match(p) {
				out = append(out, p)
			}
		}
	}
	find(func(p *Pkg) bool { return strings.EqualFold(p.Name, name) })
	if len(out) == 0 {
		find(func(p *Pkg) bool {
			for _, a := range p.Aliases {
				if a == name {
					return true
				}
			}
			return false
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Tap == "") != (out[j].Tap == "") {
			return out[i].Tap == ""
		}
		return out[i].Kind < out[j].Kind
	})
	return
}

func cmdSearch(terms []string) error {
	w, err := load(needIndex | needPop)
	if err != nil {
		return err
	}
	list := w.search(terms)
	if len(list) == 0 {
		return w.nothing(strings.Join(terms, " "))
	}
	show := len(list)
	if !opt.all {
		show = min(show, opt.limit)
	}
	for _, p := range list[:show] {
		w.print(p, "")
	}
	if rest := len(list) - show; rest > 0 {
		fmt.Println(dim(fmt.Sprintf(" … %s, show them with pint se -a %s", plural(rest, "weaker match", "weaker matches"), strings.Join(terms, " "))))
	}
	return nil
}

func (w *World) nothing(q string) error {
	fail("nothing matches %q", q)
	if s := w.suggest(q, 5); len(s) > 0 {
		var names []string
		for _, p := range s {
			names = append(names, p.label())
		}
		say("Did you mean: %s", strings.Join(names, ", "))
	}
	return errQuiet
}

func cmdPick(terms []string) error {
	w, err := load(needIndex | needPop)
	if err != nil {
		return err
	}
	list := w.search(terms)
	if len(list) == 0 {
		return w.nothing(strings.Join(terms, " "))
	}
	sel, err := w.menu(list, "Packages to install (eg: 1 2 3, 1-3 or ^4)")
	if err != nil {
		return err
	}
	return w.install(sel)
}
