package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseSelection(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []int
		bad  bool
	}{
		{"1 2 3", []int{1, 2, 3}, false},
		{"1-3,5", []int{1, 2, 3, 5}, false},
		{"^4", []int{1, 2, 3, 5}, false},
		{"1-4 ^2-3", []int{1, 4}, false},
		{"2 2", []int{2}, false},
		{"6", nil, true},
		{"0", nil, true},
		{"3-1", nil, true},
		{"abc", nil, true},
		{"^", nil, true},
	} {
		got, err := parseSelection(c.in, 5)
		if (err != nil) != c.bad || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %v, %v", c.in, got, err)
		}
	}
}

func TestTclList(t *testing.T) {
	got := tclList(`name tree description {a {nested} b} empty {} q "two words" esc a\ b`)
	want := []string{"name", "tree", "description", "a {nested} b", "empty", "", "q", "two words", "esc", "a b"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	for _, s := range []string{"{", "{a", `a\`, `"x`, "}"} {
		tclList(s) // must not panic
	}
}

func TestPortIndexCountsCharacters(t *testing.T) {
	entry := func(name, desc string) string {
		body := fmt.Sprintf("name %s version 1.0 revision 2 description {%s} depends_lib {port:a path:lib/x.dylib:b} depends_build port:c\n", name, desc)
		return fmt.Sprintf("%s %d\n%s", name, len([]rune(body)), body)
	}
	p, err := parsePortIndex([]byte(entry("one", "ünïcödé…") + entry("two", "plain")))
	if err != nil || len(p) != 2 || p[1].Name != "two" {
		t.Fatalf("got %v, %v", p, err)
	}
	if p[0].Version != "1.0_2" || !reflect.DeepEqual(p[0].Deps, []string{"a", "b"}) {
		t.Errorf("got %+v", p[0])
	}
	if _, err := parsePortIndex([]byte("garbage\nmore\n")); err == nil {
		t.Error("damaged index accepted")
	}
}

func TestParseBrewAPI(t *testing.T) {
	later := time.Now().AddDate(1, 0, 0).Format("2006-01-02")
	payload := `{"formulae":{"rg":{"desc":"grep","stable_version":"1.2","revision":1,"stable_dependencies":["pcre2",{"rust":":build"},{"x":[":build",":test"]},{"y":":recommended"}],"bottle_checksum":"c"},
	"old":{"stable_version":"1","deprecate_args":{":date":"2020-01-01",":because":":unmaintained"},"disable_args":{":date":"` + later + `",":because":":unmaintained"}},
	"dead":{"stable_version":"1","disable_args":{":date":"2020-01-01",":because":"it broke"}}},
	"casks":{"app":{"version":"1,2","url_args":["https://e.org/a.dmg"],"depends_on_args":{":formula":["z"],":cask":["c"]},"raw_artifacts":[[":pkg",["a.pkg"]]]}},
	"formula_aliases":{"ripgrep":"rg"}}`
	b := []byte(`{"payload":` + fmt.Sprintf("%q", payload) + `}`)
	b = []byte(strings.ReplaceAll(string(b), `\t`, " "))
	pkgs, err := parseBrewAPI(b)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*Pkg{}
	for _, p := range pkgs {
		by[p.Name] = p
	}
	if rg := by["rg"]; rg.Version != "1.2_1" || !reflect.DeepEqual(rg.Deps, []string{"pcre2", "y"}) || rg.Aliases[0] != "ripgrep" || rg.NoBottle {
		t.Errorf("rg: %+v", rg)
	}
	if o := by["old"]; o.Disabled != "" || !strings.Contains(o.Deprecated, later) {
		t.Errorf("old: %+v", o)
	}
	if by["dead"].Disabled != "2020-01-01 it broke" {
		t.Errorf("dead: %+v", by["dead"])
	}
	if a := by["app"]; !a.NeedsPkg || !reflect.DeepEqual(a.Deps, []string{"z", "cask/c"}) || showVersion(a.Version) != "1" {
		t.Errorf("app: %+v", a)
	}
}

func world(p ...*Pkg) *World {
	w := &World{pkgs: p, by: map[key]*Pkg{}, inst: map[key]*Inst{}, pop: map[string]int{"brew/popular-tree": 500000}}
	for _, x := range p {
		w.by[x.key()] = x
	}
	return w
}

func TestSearchRanksExactNameFirst(t *testing.T) {
	w := world(&Pkg{Name: "popular-tree"}, &Pkg{Name: "treefmt"}, &Pkg{Name: "tree"}, &Pkg{Kind: Port, Name: "tree"},
		&Pkg{Name: "other", Desc: "draws a tree"}, &Pkg{Name: "unrelated"})
	got := w.search([]string{"Tree"})
	if len(got) != 5 || got[0].Name != "tree" || got[0].Kind != Brew || got[1].Kind != Port || got[4].Name != "other" {
		t.Errorf("wrong order: %v", got)
	}
}

func TestSuggestFindsTypos(t *testing.T) {
	w := world(&Pkg{Name: "ripgrep", Exes: []string{"rg"}}, &Pkg{Name: "firefox"}, &Pkg{Name: "dead-ripgrep", Disabled: "x"})
	for _, q := range []string{"ripgrpe", "rigrep", "rg", "ripgre"} {
		if s := w.suggest(q, 3); len(s) == 0 || s[0].Name != "ripgrep" {
			t.Errorf("%s: %v", q, s)
		}
	}
	if s := w.suggest("qqqqqq", 3); len(s) != 0 {
		t.Errorf("nonsense matched %v", s[0].Name)
	}
}

func TestClosureAndNeededBy(t *testing.T) {
	w := world(&Pkg{Name: "a", Deps: []string{"b"}}, &Pkg{Name: "b", Deps: []string{"c", "a"}}, &Pkg{Name: "c"},
		&Pkg{Kind: Port, Name: "p", Deps: []string{"c"}})
	w.inst[key{Brew, "c"}] = &Inst{Name: "c"}
	n, miss := w.closure([]*Pkg{w.by[key{Brew, "a"}]})
	if n != 2 || len(miss) != 1 || miss[0].Name != "b" {
		t.Errorf("got %d, %v", n, miss)
	}
	w.inst[key{Brew, "b"}] = &Inst{Name: "b", Deps: []string{"c"}}
	w.inst[key{Port, "p"}] = &Inst{Kind: Port, Name: "p"}
	if by := w.neededBy(w.inst[key{Brew, "c"}], nil); len(by) != 1 || by[0].Name != "b" {
		t.Errorf("a port must not count as needing a formula: %v", by)
	}
	if by := w.neededBy(w.inst[key{Brew, "c"}], map[key]bool{{Brew, "b"}: true}); len(by) != 0 {
		t.Error("packages being removed still count")
	}
}

func TestSmallHelpers(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.9", "2.0", true}, {"1.2", "1.3", false}, {"2024.1", "2025.1", false}, {"20240101", "20250101", false}, {"latest", "2", false}} {
		if _, _, got := majorJump(c.a, c.b); got != c.want {
			t.Errorf("majorJump(%s, %s) = %v", c.a, c.b, got)
		}
	}
	if !mentions("ffmpeg 9: crash on start", "ffmpeg") || mentions("ffmpeg-full crash", "ffmpeg") || mentions("please go away", "go") || !mentions("go: broken", "go") {
		t.Error("mentions")
	}
	if n := parseFreed("==> This operation would free approximately 7.5GB of disk space."); n != 7_500_000_000 {
		t.Error("parseFreed", n)
	}
	if got := parseAutoremove("x\n==> Would autoremove 2 unneeded formulae:\na\nb@3\n"); !reflect.DeepEqual(got, []string{"a", "b@3"}) {
		t.Error("parseAutoremove", got)
	}
	if clean("a\x1b[31mb\x07\nc") != "ab c" {
		t.Error("clean lets escapes through")
	}
	if roomFor(1<<30, 1<<30) || !roomFor(2<<30, 1<<30) {
		t.Error("roomFor")
	}
	if v, x := parsePortVersion("@1.2_0+a+b"); v != "1.2" || x != "+a+b" {
		t.Error("parsePortVersion", v, x)
	}
	by := map[string]*Pkg{"wget": {Name: "wget"}}
	parseVariants("wget has the variants:\n[+]ssl: x\n[+]gnutls: y\n   metalink: z\n", by)
	if by["wget"].Chosen != "+gnutls+ssl" {
		t.Error("parseVariants", by["wget"].Chosen)
	}
}

func TestPrettifierHidesTrustNag(t *testing.T) {
	p := &prettifier{}
	var out []string
	for _, l := range strings.Split("Warning: The following taps are not trusted:\n  a/b\nUntap them with:\n  https://docs.brew.sh/Tap-Trust\n==> Pouring x\nError: bad", "\n") {
		if s, ok := p.line(l); ok {
			out = append(out, s)
		}
	}
	if !reflect.DeepEqual(out, []string{" → Pouring x", " ✗ bad"}) {
		t.Errorf("got %q", out)
	}
}

func TestParseArgs(t *testing.T) {
	defer func(o options) { opt = o }(opt)
	c, a, err := parseArgs([]string{"-y", "in", "tree", "--port", "up"})
	if err != nil || c.names[0] != "in" || !reflect.DeepEqual(a, []string{"tree", "up"}) || !opt.yes || !opt.kinds[Port] {
		t.Error(c, a, err)
	}
	if c, a, _ = parseArgs([]string{"--", "up"}); c != nil || a[0] != "up" {
		t.Error("-- must search, not run a command")
	}
	if _, _, err = parseArgs([]string{"--nope"}); err == nil {
		t.Error("unknown option accepted")
	}
}

func TestDifferingKeepsOnlyUsefulFacts(t *testing.T) {
	facts := []fact[string]{
		{"same", func(string) string { return "x" }},
		{"license", func(s string) string { return map[string]string{"a": "GPL-3+", "b": "GPL-3.0-or-later"}[s] }},
		{"name", func(s string) string { return s }},
	}
	if got := differing(facts, []string{"a", "b"}); len(got) != 1 || got[0].name != "name" {
		t.Errorf("got %d facts", len(got))
	}
}

func TestPortNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.10", "1.9", true}, {"1.9", "1.10", false}, {"1.0_1", "1.0", true}, {"1.0", "1.0_1", false}, {"2.0", "1.0_5", true},
		{"1.0", "1.0", false}, {"1.0a", "1.0", true}, {"1.0", "1.0rc1", false}, {"01.2", "1.2", false}, {"20261201", "20260101", true}, {"1.0.1", "1.0", true}} {
		if got := portNewer(c.a, c.b); got != c.want {
			t.Errorf("portNewer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}
