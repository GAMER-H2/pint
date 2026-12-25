package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// output captures stdout. On failure the error carries what the tool said.
func output(c *exec.Cmd) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	if err := c.Run(); err != nil {
		return stdout.Bytes(), toolError(c, stderr.String()+stdout.String(), err)
	}
	return stdout.Bytes(), nil
}

func quiet(c *exec.Cmd) error { _, err := output(c); return err }

func toolError(c *exec.Cmd, text string, err error) error {
	var keep []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(ansiRe.ReplaceAllString(l, ""))
		if strings.HasPrefix(l, "Error:") || strings.HasPrefix(l, "fatal:") {
			keep = append(keep, strings.TrimSpace(strings.TrimPrefix(l, "Error:")))
		}
	}
	if len(keep) == 0 {
		return fmt.Errorf("%s: %w", filepath.Base(c.Path), err)
	}
	return fmt.Errorf("%s", strings.Join(keep, "\n       "))
}

// sudo uses the caller's password pop-up when there is no terminal to type in.
func sudo(args ...string) *exec.Cmd {
	if os.Getenv("SUDO_ASKPASS") != "" && !isTTY(os.Stdin) {
		args = append([]string{"-A"}, args...)
	}
	return exec.Command("/usr/bin/sudo", args...)
}

// needSudo asks for the password once, before any output starts.
func needSudo(m *MacPorts) error {
	if m == nil || !m.sudo || exec.Command("sudo", "-n", "true").Run() == nil {
		return nil
	}
	say("MacPorts needs administrator rights")
	c := sudo("-v")
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if c.Run() != nil {
		return fmt.Errorf("sudo was refused")
	}
	return nil
}

var (
	pourRe  = regexp.MustCompile(`^🍺\s+.*/(?:Cellar|Caskroom)/([^/]+)/([^:]+): (.*)$`)
	caskRe  = regexp.MustCompile(`^🍺\s+(\S+) was successfully (\w+)!`)
	portRe  = regexp.MustCompile(`^--->\s+(.*)$`)
	noiseRe = regexp.MustCompile(`^(#|--->  (No broken|Scanning binaries|Cleaning )|Already downloaded|This is a Tier|  https://docs.brew.sh/Support|Please do not (file|report)|Ask the community|  https://github.com/orgs/Homebrew|You have \d|You can upgrade)`)
)

// prettifier restyles brew and port output into pint's look.
type prettifier struct {
	skipTrust bool
	notes     bool
}

func (p *prettifier) line(raw string) (string, bool) {
	l := strings.TrimRight(ansiRe.ReplaceAllString(raw, ""), " \r")
	if i := strings.LastIndexByte(l, '\r'); i >= 0 {
		l = l[i+1:]
	}
	if strings.Contains(l, "taps are not trusted:") {
		p.skipTrust = true
	}
	if p.skipTrust {
		if strings.Contains(l, "docs.brew.sh/Tap-Trust") {
			p.skipTrust = false
		}
		return "", false
	}
	switch {
	case strings.TrimSpace(l) == "" || noiseRe.MatchString(l):
		return "", false
	case pourRe.MatchString(l):
		m := pourRe.FindStringSubmatch(l)
		return green(" ✓") + " " + bold(m[1]) + " " + green(m[2]) + dim(" ("+m[3]+")"), true
	case caskRe.MatchString(l):
		m := caskRe.FindStringSubmatch(l)
		return green(" ✓") + " " + bold(m[1]) + " " + m[2], true
	case strings.HasPrefix(l, "==> "):
		t := l[4:]
		p.notes = strings.HasPrefix(t, "Caveats") || p.notes && !strings.Contains(t, " ")
		return blue(" →") + " " + t, true
	case portRe.MatchString(l):
		return blue(" →") + " " + portRe.FindStringSubmatch(l)[1], true
	case strings.HasPrefix(l, "Warning:"):
		return yellow(" !") + strings.TrimPrefix(l, "Warning:"), true
	case strings.HasPrefix(l, "Error:"):
		return red(" ✗") + strings.TrimPrefix(l, "Error:"), true
	case p.notes:
		return "   " + l, true
	}
	return dim("   " + l), true
}

// stream runs a command, restyling each line as it arrives.
func stream(c *exec.Cmd) error {
	if opt.verbose {
		fmt.Println(dim("   $ " + strings.Join(c.Args, " ")))
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return guard(c.Run)
	}
	r, w := io.Pipe()
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, w, w
	done := make(chan struct{})
	var said []string
	go func() {
		defer close(done)
		p := &prettifier{}
		br := bufio.NewReader(r)
		for {
			l, err := br.ReadString('\n')
			if l != "" {
				l = strings.TrimSuffix(l, "\n")
				if strings.HasPrefix(l, "Error:") {
					said = append(said, l)
				}
				if s, ok := p.line(l); ok {
					fmt.Println(s)
				}
			}
			if err != nil {
				return
			}
		}
	}()
	err := guard(c.Run)
	w.Close()
	<-done
	if err != nil && len(said) > 0 {
		return errShown
	}
	return err
}

var errShown = fmt.Errorf("the backend reported an error (above)")

// guard lets the child handle Ctrl-C, then reports it, so a half-finished
// brew or port run can still clean up after itself.
func guard(f func() error) error {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	defer signal.Stop(ch)
	err := f()
	select {
	case <-ch:
		return errCancel
	default:
		return err
	}
}

func dirBytes(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if st, err := d.Info(); err == nil {
				n += st.Size()
			}
		}
		return nil
	})
	return
}

// download fetches everything first, with one progress bar, so a network
// failure happens before anything on the system has changed.
func (h *Homebrew) download(k Kind, names []string, total int64) error {
	if len(names) == 0 {
		return nil
	}
	dir := filepath.Join(h.cache, "downloads")
	start := dirBytes(dir)
	var grown atomic.Int64
	stop := make(chan struct{})
	if outTTY {
		go func() {
			for {
				select {
				case <-stop:
					return
				case <-time.After(300 * time.Millisecond):
					grown.Store(max(0, dirBytes(dir)-start))
				}
			}
		}()
	}
	defer close(stop)
	what := "formulae"
	if k == Cask {
		what = "apps"
	}
	return guard(func() error {
		return spin("Downloading "+what, func() string {
			if total <= 0 {
				return human(grown.Load())
			}
			return bar(grown.Load(), total)
		}, func() error {
			args := append([]string{"fetch", "--" + map[Kind]string{Brew: "formula", Cask: "cask"}[k]}, names...)
			return quiet(h.cmd(args...))
		})
	})
}

type State struct {
	Held map[string]bool `json:"held"`
	Seen map[string]bool `json:"seen_news"`
}

func loadState() State {
	s := State{Held: map[string]bool{}, Seen: map[string]bool{}}
	if b, err := os.ReadFile(filepath.Join(stateDir(), "state.json")); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func (s State) save() {
	writeAtomic(filepath.Join(stateDir(), "state.json"), func(f *os.File) error {
		e := json.NewEncoder(f)
		e.SetIndent("", "  ")
		return e.Encode(s)
	})
}

type Event struct {
	Time     time.Time `json:"time"`
	Action   string    `json:"action"`
	Packages []string  `json:"packages"`
	OK       bool      `json:"ok"`
}

func record(action string, pkgs []string, ok bool) {
	if len(pkgs) == 0 {
		return
	}
	_ = os.MkdirAll(stateDir(), 0o755)
	f, err := os.OpenFile(filepath.Join(stateDir(), "history.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(Event{time.Now(), action, pkgs, ok})
	_, _ = f.Write(append(b, '\n'))
	// lets PintPour refresh its icon straight away
	_ = exec.Command("/usr/bin/notifyutil", "-p", "pint.changed").Run()
}

// running lists apps that are open right now.
func running(apps []string) (out []string) {
	if len(apps) == 0 {
		return nil
	}
	b, err := exec.Command("/bin/ps", "-axo", "comm=").Output()
	if err != nil {
		return nil
	}
	for _, a := range apps {
		if bytes.Contains(b, []byte(a+"/Contents/MacOS/")) {
			out = append(out, a)
		}
	}
	return
}

// tidy runs a chatty clean-up command behind a spinner.
func tidy(label string, c *exec.Cmd) error {
	if opt.verbose {
		return stream(c)
	}
	return guard(func() error {
		return spin(label, nil, func() error { return quiet(c) })
	})
}
