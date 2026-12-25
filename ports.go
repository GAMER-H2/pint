package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

type MacPorts struct {
	bin, prefix string
	sudo        bool
}

func findPort() *MacPorts {
	bin := os.Getenv("PINT_PORT")
	if bin == "" {
		bin, _ = exec.LookPath("port")
	}
	if _, err := os.Stat("/opt/local/bin/port"); bin == "" && err == nil {
		bin = "/opt/local/bin/port"
	}
	if bin == "" || bin == "none" {
		return nil
	}
	m := &MacPorts{bin: bin, prefix: filepath.Dir(filepath.Dir(bin))}
	m.sudo = syscall.Access(filepath.Join(m.prefix, "var/macports/registry"), 2) != nil
	return m
}

// cmd runs port without prompting; pint has already asked.
func (m *MacPorts) cmd(args ...string) *exec.Cmd {
	return exec.Command(m.bin, append([]string{"-N"}, args...)...)
}

func (m *MacPorts) query(args ...string) *exec.Cmd {
	return exec.Command(m.bin, append([]string{"-q"}, args...)...)
}

// root is cmd with sudo when the prefix belongs to root.
func (m *MacPorts) root(args ...string) *exec.Cmd {
	c := m.cmd(args...)
	if m.sudo {
		return sudo(append([]string{m.bin}, c.Args[1:]...)...)
	}
	return c
}

// tclList splits a Tcl list as written in PortIndex.
func tclList(s string) (out []string) {
	i := 0
	for i < len(s) {
		for i < len(s) && strings.IndexByte(" \t\n\r", s[i]) >= 0 {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '{' {
			depth, start := 1, i+1
			for i++; i < len(s) && depth > 0; i++ {
				switch s[i] {
				case '\\':
					i++
				case '{':
					depth++
				case '}':
					depth--
				}
			}
			end := min(i-1, len(s))
			out = append(out, s[start:max(start, end)])
			continue
		}
		var b strings.Builder
		quoted := s[i] == '"'
		if quoted {
			i++
		}
		for i < len(s) {
			c := s[i]
			if c == '\\' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
				i++
				continue
			}
			if quoted && c == '"' {
				i++
				break
			}
			if !quoted && strings.IndexByte(" \t\n\r", c) >= 0 {
				break
			}
			b.WriteByte(c)
			i++
		}
		out = append(out, b.String())
	}
	return
}

func parsePortIndex(data []byte) (out []*Pkg, err error) {
	for len(data) > 0 {
		nl := bytes.IndexByte(data, '\n')
		if nl < 0 {
			break
		}
		_, size, ok := strings.Cut(strings.TrimSpace(string(data[:nl])), " ")
		n, e := strconv.Atoi(size)
		data = data[nl+1:]
		if !ok || e != nil || n < 0 {
			return nil, fmt.Errorf("PortIndex is damaged; run pint up to fetch it again")
		}
		// sizes count characters, not bytes
		end := 0
		for ; n > 0 && end < len(data); n-- {
			_, w := utf8.DecodeRune(data[end:])
			end += w
		}
		// Tcl counts some emoji as two characters, so settle on a line end
		if end > 0 && data[end-1] != '\n' {
			if i := bytes.LastIndexByte(data[:end], '\n'); i > 0 {
				end = i + 1
			}
		}
		f := tclList(string(data[:end]))
		data = data[end:]
		m := map[string]string{}
		for i := 0; i+1 < len(f); i += 2 {
			m[f[i]] = f[i+1]
		}
		p := &Pkg{Kind: Port, Name: m["name"], Version: m["version"], Homepage: m["homepage"],
			Variants: tclList(m["variants"]), ReplacedBy: m["replaced_by"]}
		if r := m["revision"]; r != "" && r != "0" {
			p.Version += "_" + r
		}
		p.Desc = clean(strings.Join(tclList(m["description"]), " "))
		p.License = strings.Join(tclList(m["license"]), ", ")
		if p.ReplacedBy != "" {
			p.Disabled = "replaced by " + p.ReplacedBy
		}
		if m["known_fail"] == "yes" {
			p.Disabled = "known not to build on this system"
		}
		for _, k := range []string{"depends_lib", "depends_run"} {
			for _, d := range tclList(m[k]) {
				p.Deps = append(p.Deps, d[strings.LastIndex(d, ":")+1:])
			}
		}
		if p.Name != "" {
			out = append(out, p)
		}
	}
	return
}

func (m *MacPorts) packages() ([]*Pkg, error) {
	f, err := os.Open(filepath.Join(m.prefix, "etc/macports/sources.conf"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []*Pkg
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for n := 0; sc.Scan(); n++ {
		l := strings.Fields(sc.Text())
		if len(l) == 0 || l[0][0] == '#' {
			continue
		}
		scheme, path, _ := strings.Cut(l[0], "://")
		dir := path
		if scheme != "file" {
			path = strings.TrimSuffix(path, "/")
			for _, ext := range []string{".gz", ".bz2", ".tar"} {
				path = strings.TrimSuffix(path, ext)
			}
			dir = filepath.Join(m.prefix, "var/macports/sources", path)
		}
		idx := filepath.Join(dir, "PortIndex")
		st, err := os.Stat(idx)
		if err != nil {
			continue
		}
		pkgs, err := cached(fmt.Sprintf("port%d", n), idx, st.ModTime(), parsePortIndex)
		if err != nil {
			return nil, err
		}
		for _, p := range pkgs { // earlier sources win, as in MacPorts
			if !seen[p.Name] {
				seen[p.Name] = true
				out = append(out, p)
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("MacPorts has no ports tree yet; run pint up once to fetch it")
	}
	return out, nil
}

func parsePortVersion(s string) (version, variants string) {
	s = strings.TrimPrefix(s, "@")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s, variants = s[:i], s[i:]
	}
	return strings.TrimSuffix(s, "_0"), variants
}

func (m *MacPorts) installed() ([]*Inst, error) {
	b, err := output(m.query("installed"))
	if err != nil {
		return nil, err
	}
	want, err := output(m.query("echo", "requested"))
	if err != nil {
		return nil, err
	}
	req := map[string]bool{}
	for _, l := range strings.Split(string(want), "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			req[f[0]] = true
		}
	}
	held := loadState().Held
	var out []*Inst
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 || f[2] != "(active)" {
			continue
		}
		i := &Inst{Kind: Port, Name: f[0], Request: req[f[0]], Held: held["port/"+f[0]]}
		i.Version, i.Variants = parsePortVersion(f[1])
		i.Paths, _ = filepath.Glob(filepath.Join(m.prefix, "var/macports/software", f[0]))
		if len(i.Paths) > 0 {
			if st, err := os.Stat(i.Paths[0]); err == nil {
				i.Time = st.ModTime().Unix()
			}
		}
		out = append(out, i)
	}
	return out, nil
}

func (m *MacPorts) outdated() (out []*Upgrade, err error) {
	if up, ok := m.peekOutdated(); ok {
		return up, nil
	}
	b, err := output(m.query("outdated"))
	if err != nil {
		return nil, err
	}
	held := loadState().Held
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || f[2] != "<" {
			continue
		}
		u := &Upgrade{Kind: Port, Name: f[0], Held: held["port/"+f[0]]}
		u.Old, _ = parsePortVersion(f[1])
		u.New, _ = parsePortVersion(f[3])
		out = append(out, u)
	}
	return
}

func (m *MacPorts) list(expr string) (out []string) {
	b, err := output(m.query("echo", expr))
	if err != nil {
		return nil
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			out = append(out, f[0])
		}
	}
	return
}

// archives are the places a prebuilt copy of a port may live.
func (p *Pkg) archives() []string {
	v := p.Version
	if !strings.Contains(v, "_") {
		v += "_0"
	}
	major, _, _ := strings.Cut(osRelease(), ".")
	arch := map[string]string{"arm64": "arm64", "amd64": "x86_64"}[runtime.GOARCH]
	base := "https://packages.macports.org/" + p.Name + "/" + p.Name + "-" + v + p.Chosen + "."
	return []string{base + "darwin_" + major + "." + arch + ".tbz2", base + "darwin_any.noarch.tbz2", base + "darwin_" + major + ".noarch.tbz2"}
}

// defaultVariants fills in the variants a plain install would use. They are
// part of the archive's file name and are not listed in PortIndex.
func (m *MacPorts) defaultVariants(pkgs []*Pkg) {
	by := map[string]*Pkg{}
	args := []string{"variants"}
	for _, p := range pkgs {
		if p.Kind == Port && p.Chosen == "" && len(p.Variants) > 0 && (len(p.Variants) > 1 || p.Variants[0] != "universal") {
			by[p.Name] = p
			args = append(args, p.Name)
		}
	}
	if m == nil || len(by) == 0 {
		return
	}
	b, err := output(m.cmd(args...))
	if err != nil {
		return
	}
	parseVariants(string(b), by)
}

func parseVariants(s string, by map[string]*Pkg) {
	var cur *Pkg
	on := map[string][]string{}
	for _, l := range strings.Split(s, "\n") {
		if name, _, ok := strings.Cut(l, " has the"); ok {
			cur = by[name]
		} else if v, ok := strings.CutPrefix(strings.TrimSpace(l), "[+]"); ok && cur != nil {
			v, _, _ = strings.Cut(v, ":")
			on[cur.Name] = append(on[cur.Name], v)
		}
	}
	for n, v := range on {
		sort.Strings(v)
		by[n].Chosen = "+" + strings.Join(v, "+")
	}
}

func osRelease() string { s, _ := syscall.Sysctl("kern.osrelease"); return s }
