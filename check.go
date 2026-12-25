package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// checkItem is one line of the report PintPour reads.
type checkItem struct {
	Source string `json:"source"`
	Name   string `json:"name"`
	Old    string `json:"old"`
	New    string `json:"new"`
}

type checkReport struct {
	Upgrades     []checkItem `json:"upgrades"`
	Held         []checkItem `json:"held"`
	SelfUpdating []checkItem `json:"selfUpdating"`
	Running      []string    `json:"running"` // open apps the upgrade may close
	Errors       []string    `json:"errors"`
}

func checkItems(ups []*Upgrade) []checkItem {
	out := []checkItem{} // never null in JSON
	for _, u := range ups {
		if u.New == "latest" {
			continue // no version to compare, so it would always look outdated
		}
		src := u.Kind.String()
		if u.Tap != "" {
			src = u.Tap
		}
		out = append(out, checkItem{src, u.Name, showVersion(u.Old), showVersion(u.New)})
	}
	return out
}

// cmdCheck refreshes the lists without ever needing a password, so it can run
// unattended.
func cmdCheck() error {
	w, err := load(0)
	if err != nil {
		return err
	}
	var e1, e2 error
	_ = spin("Refreshing package lists", nil, func() error {
		var wg sync.WaitGroup
		if w.brew != nil {
			wg.Add(1)
			go func() { defer wg.Done(); e1 = quiet(w.brew.cmd("update")) }()
		}
		if w.port != nil && len(w.port.list("installed")) > 0 {
			wg.Add(1)
			go func() { defer wg.Done(); e2 = w.port.peek() }()
		}
		wg.Wait()
		return nil
	})
	var errs []string
	for n, e := range []error{e1, e2} {
		if e != nil {
			errs = append(errs, []string{"Homebrew", "MacPorts"}[n]+": "+clean(e.Error()))
		}
	}
	return w.printOutdated(errs)
}

func (w *World) printOutdated(errs []string) error {
	ups, held, selfUp, err := w.collect()
	if err != nil {
		return err
	}
	if opt.json {
		r := checkReport{checkItems(ups), checkItems(held), checkItems(selfUp), []string{}, append([]string{}, errs...)}
		for _, u := range ups {
			if u.inst != nil {
				for _, a := range running(u.inst.Apps) {
					r.Running = append(r.Running, strings.TrimSuffix(filepath.Base(a), ".app"))
				}
			}
		}
		return json.NewEncoder(os.Stdout).Encode(r)
	}
	for _, e := range errs {
		warn("could not refresh %s", e)
	}
	line := func(u *Upgrade, tag string) {
		fmt.Printf("%s %s → %s%s\n", u.label(), red(showVersion(u.Old)), green(showVersion(u.New)), dim(tag))
	}
	for _, u := range ups {
		line(u, "")
	}
	for _, u := range held {
		line(u, " (held)")
	}
	for _, u := range selfUp {
		line(u, " (updates itself)")
	}
	if len(ups)+len(held)+len(selfUp) == 0 {
		okay("Everything is up to date")
	}
	return nil
}

func (m *MacPorts) peekPath() string { return filepath.Join(cacheDir(), "PortIndex") }

// peek downloads the current port list into pint's own cache. The real ports
// tree belongs to root; this copy only answers "is there something newer?"
// and is never used to install anything.
func (m *MacPorts) peek() error {
	major, _, _ := strings.Cut(osRelease(), ".")
	arch := "i386"
	if runtime.GOARCH == "arm64" {
		arch = "arm"
	}
	if err := os.MkdirAll(cacheDir(), 0o755); err != nil {
		return err
	}
	src := "rsync://rsync.macports.org/macports/release/tarballs/PortIndex_darwin_" + major + "_" + arch + "/PortIndex"
	return quiet(exec.Command("/usr/bin/rsync", "-z", "--timeout=30", src, m.peekPath()))
}

// peekOutdated compares installed ports with the peeked list. ok is false when
// the real ports tree is at least as fresh.
func (m *MacPorts) peekOutdated() (out []*Upgrade, ok bool) {
	st, err := os.Stat(m.peekPath())
	if err != nil {
		return nil, false
	}
	trees, _ := filepath.Glob(filepath.Join(m.prefix, "var/macports/sources/*/macports/release/tarballs/ports/PortIndex"))
	for _, t := range trees {
		if s, err := os.Stat(t); err == nil && !s.ModTime().Before(st.ModTime()) {
			return nil, false
		}
	}
	inst, err := m.installed()
	if err != nil {
		return nil, false
	}
	pkgs, err := cached("peek", m.peekPath(), st.ModTime(), parsePortIndex)
	if err != nil {
		return nil, false
	}
	newest := map[string]string{}
	for _, p := range pkgs {
		newest[p.Name] = p.Version
	}
	for _, i := range inst {
		if v := newest[i.Name]; v != "" && portNewer(v, i.Version) {
			out = append(out, &Upgrade{Kind: Port, Name: i.Name, Old: i.Version, New: v, Held: i.Held})
		}
	}
	return out, true
}

// portNewer compares "version_revision" strings.
func portNewer(a, b string) bool {
	split := func(s string) (string, string) {
		if i := strings.LastIndexByte(s, '_'); i > 0 && strings.Trim(s[i+1:], "0123456789") == "" {
			return s[:i], s[i+1:]
		}
		return s, "0"
	}
	av, ar := split(a)
	bv, br := split(b)
	if c := vercmp(av, bv); c != 0 {
		return c > 0
	}
	return vercmp(ar, br) > 0
}

// vercmp follows the RPM rules MacPorts uses.
func vercmp(a, b string) int {
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	alpha := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
	for a != "" && b != "" {
		skip := func(s string) string {
			for s != "" && !digit(s[0]) && !alpha(s[0]) {
				s = s[1:]
			}
			return s
		}
		a, b = skip(a), skip(b)
		if a == "" || b == "" {
			break
		}
		if digit(a[0]) != digit(b[0]) {
			if digit(a[0]) {
				return 1
			}
			return -1
		}
		same := alpha
		if digit(a[0]) {
			same = digit
		}
		take := func(s string) (string, string) {
			n := 0
			for n < len(s) && same(s[n]) {
				n++
			}
			return s[:n], s[n:]
		}
		var x, y string
		x, a = take(a)
		y, b = take(b)
		if digit(x[0]) {
			x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
			if len(x) != len(y) {
				return len(x) - len(y)
			}
		}
		if c := strings.Compare(x, y); c != 0 {
			return c
		}
	}
	return len(a) - len(b)
}
