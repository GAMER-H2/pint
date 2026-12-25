package main

import (
	"encoding/gob"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

type Homebrew struct {
	bin, prefix, cache string
}

func findBrew() *Homebrew {
	bin := os.Getenv("PINT_BREW")
	if bin == "" {
		bin, _ = exec.LookPath("brew")
	}
	for _, p := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
		if _, err := os.Stat(p); bin == "" && err == nil {
			bin = p
		}
	}
	if bin == "" || bin == "none" {
		return nil
	}
	h := &Homebrew{bin: bin, prefix: filepath.Dir(filepath.Dir(bin)), cache: os.Getenv("HOMEBREW_CACHE")}
	if h.cache == "" {
		h.cache = filepath.Join(home(), "Library/Caches/Homebrew")
	}
	return h
}

func (h *Homebrew) cmd(args ...string) *exec.Cmd {
	c := exec.Command(h.bin, args...)
	c.Env = append(os.Environ(), "HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_ASK=1", "HOMEBREW_NO_ENV_HINTS=1", "HOMEBREW_NO_INSTALL_CLEANUP=1")
	return c
}

// apiFile is Homebrew's own copy of the package database.
func (h *Homebrew) apiFile() (string, time.Time) {
	files, _ := filepath.Glob(filepath.Join(h.cache, "api/internal/packages.*.jws.json"))
	best, when := "", time.Time{}
	for _, f := range files {
		if st, err := os.Stat(f); err == nil && st.ModTime().After(when) {
			best, when = f, st.ModTime()
		}
	}
	return best, when
}

type rawFormula struct {
	Aliases    []string `json:"aliases"`
	Oldnames   []string `json:"oldnames"`
	Desc       string   `json:"desc"`
	Homepage   string   `json:"homepage"`
	License    any      `json:"license"`
	Executable []string `json:"executables"`
	Deps       []any    `json:"stable_dependencies"`
	Version    string   `json:"stable_version"`
	Revision   int      `json:"revision"`
	Caveats    string   `json:"caveats"`
	Deprecate  any      `json:"deprecate_args"`
	Disable    any      `json:"disable_args"`
	Manifest   string   `json:"bottle_manifest_checksum"`
	Bottle     string   `json:"bottle_checksum"`
}

type rawCask struct {
	Desc        string            `json:"desc"`
	Homepage    string            `json:"homepage"`
	Names       []string          `json:"names"`
	URL         []any             `json:"url_args"`
	Version     string            `json:"version"`
	AutoUpdates bool              `json:"auto_updates"`
	Depends     map[string]any    `json:"depends_on_args"`
	Deprecate   any               `json:"deprecate_args"`
	Disable     any               `json:"disable_args"`
	Caveats     any               `json:"raw_caveats"`
	Artifacts   []json.RawMessage `json:"raw_artifacts"`
}

// lifecycle describes a deprecation or disable stanza. A date in the future
// means the change has been announced but has not happened yet.
func lifecycle(v any) (text string, active bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return "", false
	}
	date, _ := m[":date"].(string)
	why, _ := m[":because"].(string)
	why = strings.ReplaceAll(strings.TrimPrefix(why, ":"), "_", " ")
	active = date <= time.Now().Format("2006-01-02")
	return strings.TrimSpace(date + " " + clean(why)), active
}

func strList(v any) (out []string) {
	switch x := v.(type) {
	case string:
		out = append(out, x)
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	}
	return
}

func runtimeDeps(raw []any) (out []string) {
	for _, d := range raw {
		switch x := d.(type) {
		case string:
			out = append(out, x)
		case map[string]any:
			for name, tags := range x {
				run := true
				for _, t := range strList(tags) {
					if t == ":build" || t == ":test" || t == ":optional" {
						run = false
					}
				}
				if run {
					out = append(out, name)
				}
			}
		}
	}
	return
}

func parseBrewAPI(data []byte) ([]*Pkg, error) {
	var jws struct {
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal(data, &jws); err != nil {
		return nil, err
	}
	var db struct {
		Formulae       map[string]rawFormula `json:"formulae"`
		Casks          map[string]rawCask    `json:"casks"`
		Aliases        map[string]string     `json:"formula_aliases"`
		FormulaRenames map[string]string     `json:"formula_renames"`
		CaskRenames    map[string]string     `json:"cask_renames"`
	}
	if err := json.Unmarshal([]byte(jws.Payload), &db); err != nil {
		return nil, err
	}
	var out []*Pkg
	byKey := map[key]*Pkg{}
	add := func(p *Pkg) { out = append(out, p); byKey[p.key()] = p }
	stages := func(p *Pkg, dep, dis any) {
		if t, on := lifecycle(dis); t != "" && on {
			p.Disabled = t
		} else if t != "" {
			p.Deprecated = "will be disabled " + t
		}
		if t, on := lifecycle(dep); t != "" && on && p.Deprecated == "" && p.Disabled == "" {
			p.Deprecated = "deprecated " + t
		}
	}
	for name, f := range db.Formulae {
		p := &Pkg{Kind: Brew, Name: name, Version: f.Version, Desc: clean(f.Desc), Homepage: f.Homepage,
			Aliases: append(f.Aliases, f.Oldnames...), Exes: f.Executable, Deps: runtimeDeps(f.Deps),
			Caveats: f.Caveats, Digest: f.Manifest, NoBottle: f.Bottle == ""}
		if f.Revision > 0 {
			p.Version += fmt.Sprintf("_%d", f.Revision)
		}
		p.License = licenseText(f.License)
		stages(p, f.Deprecate, f.Disable)
		add(p)
	}
	for name, c := range db.Casks {
		p := &Pkg{Kind: Cask, Name: name, Version: c.Version, Desc: clean(c.Desc), Homepage: c.Homepage,
			Names: c.Names, AutoUpdate: c.AutoUpdates}
		if s := strList(c.Caveats); len(s) > 0 {
			p.Caveats = s[0]
		}
		if len(c.URL) > 0 {
			p.URL, _ = c.URL[0].(string)
		}
		p.Deps = strList(c.Depends[":formula"])
		for _, d := range strList(c.Depends[":cask"]) {
			p.Deps = append(p.Deps, "cask/"+d)
		}
		for _, a := range c.Artifacts {
			if strings.HasPrefix(string(a), `[":pkg"`) || strings.HasPrefix(string(a), `[":installer"`) {
				p.NeedsPkg = true
			}
		}
		stages(p, c.Deprecate, c.Disable)
		add(p)
	}
	alias := func(k Kind, m map[string]string) {
		for from, to := range m {
			if p := byKey[key{k, to}]; p != nil {
				p.Aliases = append(p.Aliases, from)
			}
		}
	}
	alias(Brew, db.Aliases)
	alias(Brew, db.FormulaRenames)
	alias(Cask, db.CaskRenames)
	for _, p := range out {
		sort.Strings(p.Aliases)
		p.Aliases = uniq(p.Aliases)
	}
	return out, nil
}

func licenseText(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimPrefix(x, ":")
	case []any:
		var s []string
		for _, e := range x {
			s = append(s, licenseText(e))
		}
		return strings.Join(s, ", ")
	case map[string]any:
		var s []string
		for k, e := range x {
			switch k {
			case ":any_of":
				s = append(s, strings.ReplaceAll(licenseText(e), ", ", " or "))
			case ":all_of":
				s = append(s, strings.ReplaceAll(licenseText(e), ", ", " and "))
			default:
				s = append(s, k)
			}
		}
		return strings.Join(s, ", ")
	}
	return ""
}

func uniq(s []string) []string {
	out := s[:0]
	for i, x := range s {
		if i == 0 || x != s[i-1] {
			out = append(out, x)
		}
	}
	return out
}

func (h *Homebrew) packages() ([]*Pkg, error) {
	file, when := h.apiFile()
	if file == "" {
		if err := spin("Fetching the Homebrew package list", nil, func() error { return quiet(h.cmd("update")) }); err != nil {
			return nil, err
		}
		// brew only writes the database once something needs it
		_ = quiet(h.cmd("info", "--json=v2", "ca-certificates"))
		if file, when = h.apiFile(); file == "" {
			return nil, fmt.Errorf("Homebrew has no package database yet; pint needs Homebrew 6 or newer in its default API mode")
		}
	}
	pkgs, err := cached("brew", file, when, parseBrewAPI)
	if err != nil {
		return nil, fmt.Errorf("reading Homebrew's package list: %w", err)
	}
	return append(pkgs, h.tapPackages()...), nil
}

// cached keeps a compact copy of a parsed index, keyed on the source file.
func cached(name, src string, when time.Time, parse func([]byte) ([]*Pkg, error)) ([]*Pkg, error) {
	const format = 4 // raise when Pkg or a parser changes
	type entry struct {
		Format int
		Src    string
		When   int64
		Day    string // lifecycle dates are evaluated against today
		Pkgs   []*Pkg
	}
	path := filepath.Join(cacheDir(), name+".gob")
	day := time.Now().Format("2006-01-02")
	if f, err := os.Open(path); err == nil {
		var e entry
		err = gob.NewDecoder(f).Decode(&e)
		f.Close()
		if err == nil && e.Format == format && e.Src == src && e.When == when.UnixNano() && e.Day == day {
			return e.Pkgs, nil
		}
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return nil, err
	}
	pkgs, err := parse(data)
	if err != nil {
		return nil, err
	}
	writeAtomic(path, func(f *os.File) error {
		return gob.NewEncoder(f).Encode(entry{format, src, when.UnixNano(), day, pkgs})
	})
	return pkgs, nil
}

func writeAtomic(path string, fn func(*os.File) error) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp*")
	if err != nil {
		return
	}
	err = fn(f)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil || os.Rename(f.Name(), path) != nil {
		os.Remove(f.Name())
	}
}

var (
	rbDesc = regexp.MustCompile(`(?m)^\s*desc\s+["'](.+?)["']\s*$`)
	rbVer  = regexp.MustCompile(`(?m)^\s*version\s+["'](.+?)["']`)
	rbURL  = regexp.MustCompile(`(?m)^\s*url\s+["'](.+?)["']`)
	rbHome = regexp.MustCompile(`(?m)^\s*homepage\s+["'](.+?)["']`)
	urlVer = regexp.MustCompile(`[-_/v]v?(\d+(?:\.\d+)+)`)
)

func (h *Homebrew) trust() func(tap, name string, k Kind) bool {
	dir := os.Getenv("HOMEBREW_USER_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(home(), ".homebrew")
		if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
			dir = filepath.Join(x, "homebrew")
		}
	}
	var t struct {
		Taps     []string `json:"trustedtaps"`
		Formulae []string `json:"trustedformulae"`
		Casks    []string `json:"trustedcasks"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "trust.json")); err == nil {
		_ = json.Unmarshal(b, &t)
	}
	set := map[string]bool{}
	for _, x := range t.Taps {
		set["t:"+x] = true
	}
	for _, x := range t.Formulae {
		set["0:"+x] = true
	}
	for _, x := range t.Casks {
		set["1:"+x] = true
	}
	return func(tap, name string, k Kind) bool {
		return strings.HasPrefix(tap, "homebrew/") || set["t:"+tap] || set[fmt.Sprintf("%d:%s/%s", k, tap, name)]
	}
}

func (h *Homebrew) library() string {
	if d := filepath.Join(h.prefix, "Library/Taps"); dirExists(d) {
		return d
	}
	return filepath.Join(h.prefix, "Homebrew/Library/Taps")
}

func (h *Homebrew) taps() (out []string) {
	dirs, _ := filepath.Glob(filepath.Join(h.library(), "*/homebrew-*"))
	for _, d := range dirs {
		out = append(out, filepath.Base(filepath.Dir(d))+"/"+strings.TrimPrefix(filepath.Base(d), "homebrew-"))
	}
	return
}

// tapPackages reads third-party definitions as text. They are never executed,
// so listing an untrusted tap is safe.
func (h *Homebrew) tapPackages() (out []*Pkg) {
	trusted := h.trust()
	for _, tap := range h.taps() {
		if tap == "homebrew/core" || tap == "homebrew/cask" {
			continue
		}
		user, repo, _ := strings.Cut(tap, "/")
		root := filepath.Join(h.library(), user, "homebrew-"+repo)
		formulaDir := root
		for _, d := range []string{"HomebrewFormula", "Formula"} {
			if dirExists(filepath.Join(root, d)) {
				formulaDir = filepath.Join(root, d)
			}
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			inCask := strings.HasPrefix(rel, "Casks/")
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") && rel != "." || d.Name() == "cmd" || d.Name() == "lib" {
					return filepath.SkipDir
				}
				return nil
			}
			okDir := inCask || filepath.Dir(path) == formulaDir || formulaDir != root && strings.HasPrefix(path, formulaDir+"/")
			if !strings.HasSuffix(path, ".rb") || !okDir || !d.Type().IsRegular() {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			p := &Pkg{Kind: Brew, Name: strings.TrimSuffix(d.Name(), ".rb"), Tap: tap, NoBottle: true, Version: "?"}
			if inCask {
				p.Kind = Cask
			}
			get := func(re *regexp.Regexp) string {
				if m := re.FindSubmatch(b); m != nil {
					return clean(string(m[1]))
				}
				return ""
			}
			p.Desc, p.Homepage = get(rbDesc), get(rbHome)
			if v := get(rbVer); v != "" {
				p.Version = v
			} else if m := urlVer.FindStringSubmatch(get(rbURL)); m != nil {
				p.Version = m[1]
			}
			p.Untrusted = !trusted(tap, p.Name, p.Kind)
			out = append(out, p)
			return nil
		})
	}
	return
}

func (h *Homebrew) installed() (out []*Inst) {
	racks, _ := os.ReadDir(filepath.Join(h.prefix, "Cellar"))
	for _, r := range racks {
		rack := filepath.Join(h.prefix, "Cellar", r.Name())
		kegs, _ := os.ReadDir(rack)
		var newest os.FileInfo
		i := &Inst{Kind: Brew, Name: r.Name(), Request: true}
		for _, k := range kegs {
			st, err := k.Info()
			if err != nil || !k.IsDir() || strings.HasPrefix(k.Name(), ".") {
				continue
			}
			i.Paths = append(i.Paths, filepath.Join(rack, k.Name()))
			if newest == nil || st.ModTime().After(newest.ModTime()) {
				newest = st
				i.Version = k.Name()
			}
		}
		if i.Version == "" {
			continue
		}
		if t, err := os.Readlink(filepath.Join(h.prefix, "opt", r.Name())); err == nil && dirExists(filepath.Join(rack, filepath.Base(t))) {
			i.Version = filepath.Base(t)
		}
		var rc struct {
			Request *bool `json:"installed_on_request"`
			Time    int64 `json:"time"`
			Deps    []struct {
				Name   string `json:"full_name"`
				Direct bool   `json:"declared_directly"`
			} `json:"runtime_dependencies"`
			Source struct {
				Tap string `json:"tap"`
			} `json:"source"`
		}
		if b, err := os.ReadFile(filepath.Join(rack, i.Version, "INSTALL_RECEIPT.json")); err == nil && json.Unmarshal(b, &rc) == nil {
			i.Request = rc.Request == nil || *rc.Request
			i.Time, i.Tap = rc.Time, officialTap(rc.Source.Tap)
			for _, d := range rc.Deps {
				n := d.Name[strings.LastIndex(d.Name, "/")+1:]
				i.Deps = append(i.Deps, n)
				if d.Direct {
					i.Direct = append(i.Direct, n)
				}
			}
		}
		_, err := os.Lstat(filepath.Join(h.prefix, "var/homebrew/pinned", i.Name))
		i.Held = err == nil
		out = append(out, i)
	}
	rooms, _ := os.ReadDir(filepath.Join(h.prefix, "Caskroom"))
	for _, r := range rooms {
		room := filepath.Join(h.prefix, "Caskroom", r.Name())
		i := &Inst{Kind: Cask, Name: r.Name(), Request: true, Paths: []string{room}}
		var rc struct {
			Request *bool `json:"installed_on_request"`
			Time    int64 `json:"time"`
			Deps    map[string][]struct {
				Name string `json:"full_name"`
			} `json:"runtime_dependencies"`
			Source struct {
				Tap     string `json:"tap"`
				Version string `json:"version"`
			} `json:"source"`
			Artifacts []map[string]json.RawMessage `json:"uninstall_artifacts"`
		}
		if b, err := os.ReadFile(filepath.Join(room, ".metadata/INSTALL_RECEIPT.json")); err == nil {
			_ = json.Unmarshal(b, &rc)
		}
		i.Request = rc.Request == nil || *rc.Request
		i.Time, i.Tap, i.Version = rc.Time, officialTap(rc.Source.Tap), rc.Source.Version
		for kind, ds := range rc.Deps {
			for _, d := range ds {
				n := d.Name[strings.LastIndex(d.Name, "/")+1:]
				if kind == "cask" {
					n = "cask/" + n
				}
				i.Deps = append(i.Deps, n)
			}
		}
		appdir := caskAppdir(filepath.Join(room, ".metadata/config.json"))
		for _, a := range rc.Artifacts {
			var app []any
			if json.Unmarshal(a["app"], &app) != nil || len(app) == 0 {
				continue
			}
			name, _ := app[0].(string)
			if len(app) > 1 {
				if m, ok := app[1].(map[string]any); ok {
					if t, ok := m["target"].(string); ok {
						name = t
					}
				}
			}
			if !strings.HasPrefix(name, "/") {
				name = filepath.Join(appdir, filepath.Base(name))
			}
			if strings.HasSuffix(name, ".app") && dirExists(name) {
				i.Apps = append(i.Apps, name)
			}
		}
		if i.Version == "" {
			vs, _ := os.ReadDir(filepath.Join(room, ".metadata"))
			var when time.Time
			for _, v := range vs {
				if st, err := v.Info(); err == nil && v.IsDir() && st.ModTime().After(when) {
					i.Version, when = v.Name(), st.ModTime()
				}
			}
		}
		if i.Version == "" {
			continue // leftover folder, nothing installed
		}
		_, err := os.Lstat(filepath.Join(h.prefix, "var/homebrew/pinned_casks", i.Name))
		i.Held = err == nil
		out = append(out, i)
	}
	return
}

// caskAppdir honours --appdir and HOMEBREW_CASK_OPTS as recorded at install.
func caskAppdir(config string) string {
	dir := "/Applications"
	var c map[string]map[string]any
	if b, err := os.ReadFile(config); err == nil && json.Unmarshal(b, &c) == nil {
		for _, level := range []string{"default", "env", "explicit"} {
			if d, ok := c[level]["appdir"].(string); ok && filepath.IsAbs(d) {
				dir = d
			}
		}
	}
	return dir
}

func officialTap(t string) string {
	if t == "homebrew/core" || t == "homebrew/cask" {
		return ""
	}
	return t
}

// outdated asks brew itself, so pint never disagrees with it.
func (h *Homebrew) outdated(greedy bool) ([]*Upgrade, error) {
	args := []string{"outdated", "--json=v2"}
	if greedy {
		args = append(args, "--greedy")
	}
	b, err := output(h.cmd(args...))
	if err != nil {
		return nil, err
	}
	type item struct {
		Name      string   `json:"name"`
		Installed []string `json:"installed_versions"`
		Current   string   `json:"current_version"`
		Pinned    bool     `json:"pinned"`
	}
	var v struct {
		Formulae []item `json:"formulae"`
		Casks    []item `json:"casks"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("brew outdated: %w", err)
	}
	var out []*Upgrade
	for k, list := range [][]item{v.Formulae, v.Casks} {
		for _, i := range list {
			u := &Upgrade{Kind: Kind(k), New: i.Current, Held: i.Pinned}
			u.Name = i.Name[strings.LastIndex(i.Name, "/")+1:]
			if n := strings.LastIndex(i.Name, "/"); n > 0 {
				u.Tap = officialTap(i.Name[:n])
			}
			if len(i.Installed) > 0 {
				u.Old = i.Installed[len(i.Installed)-1]
			}
			out = append(out, u)
		}
	}
	return out, nil
}

var (
	autoremoveRe = regexp.MustCompile(`(?s)Would autoremove \d+ unneeded formulae?:\n(.*?)(?:\n==>|\z)`)
	freeRe       = regexp.MustCompile(`free approximately ([\d.]+)\s*([KMGT]?B)`)
)

func parseAutoremove(s string) (out []string) {
	if m := autoremoveRe.FindStringSubmatch(s); m != nil {
		for _, l := range strings.Fields(m[1]) {
			out = append(out, l)
		}
	}
	return
}

func parseFreed(s string) int64 {
	m := freeRe.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	var f float64
	fmt.Sscanf(m[1], "%f", &f)
	mult := map[string]float64{"B": 1, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12}[m[2]]
	return int64(f * mult)
}

func home() string { h, _ := os.UserHomeDir(); return h }
func cacheDir() string {
	if d := os.Getenv("PINT_CACHE"); d != "" {
		return d
	}
	return filepath.Join(home(), "Library/Caches/pint")
}
func stateDir() string {
	if d := os.Getenv("PINT_STATE"); d != "" {
		return d
	}
	return filepath.Join(home(), "Library/Application Support/pint")
}
func dirExists(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

// diskUse adds up allocated blocks, counting hard links once.
func diskUse(paths ...string) (n int64) {
	seen := map[uint64]bool{}
	for _, p := range paths {
		_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if st, err := d.Info(); err == nil {
				if s, ok := st.Sys().(*syscall.Stat_t); ok {
					if s.Nlink > 1 && !d.IsDir() {
						if seen[s.Ino] {
							return nil
						}
						seen[s.Ino] = true
					}
					n += s.Blocks * 512
				}
			}
			return nil
		})
	}
	return
}

func (i *Inst) size() int64 { return diskUse(append(append([]string{}, i.Paths...), i.Apps...)...) }

func freeSpace(path string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
