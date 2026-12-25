package main

import (
	"strings"
)

type Kind int

const (
	Brew Kind = iota
	Cask
	Port
)

var kindNames = []string{"brew", "cask", "port"}

func (k Kind) String() string { return kindNames[k] }

// Pkg is a package that can be installed.
type Pkg struct {
	Kind       Kind
	Name       string
	Tap        string // empty for the official repositories
	Version    string
	Desc       string
	Homepage   string
	License    string
	Aliases    []string // aliases and former names
	Names      []string // display names of apps
	Exes       []string
	Deps       []string // runtime dependencies; "cask/x" for casks
	Variants   []string
	Chosen     string // port variants an install would use, "+a+b"
	Deprecated string
	Disabled   string
	Caveats    string
	URL        string // cask download
	Digest     string // bottle manifest
	NoBottle   bool
	AutoUpdate bool
	NeedsPkg   bool // cask that runs a macOS installer
	ReplacedBy string
	Untrusted  bool
}

type key struct {
	Kind Kind
	Name string
}

func (p *Pkg) key() key { return key{p.Kind, p.Name} }

// arg is how the backend wants the package named.
func (p *Pkg) arg() string {
	if p.Tap != "" {
		return p.Tap + "/" + p.Name
	}
	return p.Name
}

// Inst is an installed package.
type Inst struct {
	Kind     Kind
	Name     string
	Tap      string
	Version  string
	Variants string
	Request  bool // asked for by the user, not pulled in as a dependency
	Held     bool
	Paths    []string
	Apps     []string
	Deps     []string // everything it needs, however indirectly
	Direct   []string // only what it names itself
	Time     int64
}

func (i *Inst) key() key { return key{i.Kind, i.Name} }

func label(k Kind, tap, name string) string {
	switch {
	case tap != "" && tap != "homebrew/core" && tap != "homebrew/cask":
		return purple(tap+"/") + bold(name)
	case k == Cask:
		return purple("cask/") + bold(name)
	case k == Port:
		return cyan("port/") + bold(name)
	}
	return yellow("brew/") + bold(name)
}
func (p *Pkg) label() string  { return label(p.Kind, p.Tap, p.Name) }
func (i *Inst) label() string { return label(i.Kind, i.Tap, i.Name) }

// splitSpec turns "cask/firefox" into a kind filter and a name. Names that
// belong to a third-party tap ("user/tap/name") are returned with the tap.
func splitSpec(s string) (kinds []Kind, tap, name string) {
	parts := strings.Split(s, "/")
	if len(parts) == 2 {
		for k, n := range kindNames {
			if parts[0] == n {
				return []Kind{Kind(k)}, "", parts[1]
			}
		}
	}
	if len(parts) == 3 {
		return nil, parts[0] + "/" + parts[1], parts[2]
	}
	return nil, "", s
}

func (o *options) wants(k Kind) bool { return len(o.kinds) == 0 || o.kinds[k] }

// majorJump reports a change in the leading version number, ignoring
// date-style versions where that number carries no meaning.
func majorJump(old, new string) (string, string, bool) {
	lead := func(s string) string {
		s = strings.TrimPrefix(s, "v")
		i := strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' })
		if i < 0 {
			i = len(s)
		}
		return s[:i]
	}
	a, b := lead(old), lead(new)
	return a, b, a != "" && b != "" && a != b && len(a) < 4 && len(b) < 4
}
