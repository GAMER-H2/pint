package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"
)

var (
	useColor  = false
	outTTY    = isTTY(os.Stdout)
	stdin     = bufio.NewReader(os.Stdin)
	ansiRe    = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	errCancel = fmt.Errorf("cancelled")
)

type winsize struct{ Row, Col, X, Y uint16 }

func getWinsize(f *os.File) (winsize, bool) {
	var ws winsize
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&ws)))
	return ws, e == 0
}

func isTTY(f *os.File) bool { _, ok := getWinsize(f); return ok }

// width is the usable terminal width, capped so tables stay readable.
func width() int {
	w := 80
	if ws, ok := getWinsize(os.Stdout); ok && ws.Col > 0 {
		w = int(ws.Col)
	} else if c, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && c > 0 {
		w = c
	}
	return max(30, min(w, 100))
}

func paint(code, s string) string {
	if !useColor || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}
func bold(s string) string   { return paint("1", s) }
func dim(s string) string    { return paint("2", s) }
func red(s string) string    { return paint("1;31", s) }
func green(s string) string  { return paint("1;32", s) }
func yellow(s string) string { return paint("1;33", s) }
func blue(s string) string   { return paint("1;34", s) }
func purple(s string) string { return paint("1;35", s) }
func cyan(s string) string   { return paint("1;36", s) }

func visLen(s string) int { return utf8.RuneCountInString(ansiRe.ReplaceAllString(s, "")) }
func pad(s string, n int) string {
	if d := n - visLen(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}
func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 2 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

// clean removes control characters from text that came from the network or a
// package definition, so it cannot drive the terminal.
func clean(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if r < 32 || (r >= 127 && r < 160) {
			return -1
		}
		return r
	}, s)
}

func wrap(s string, w int) []string {
	var out []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && visLen(line)+1+visLen(word) > w {
			out = append(out, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}

func say(format string, a ...any)  { fmt.Println(blue("::") + " " + bold(fmt.Sprintf(format, a...))) }
func warn(format string, a ...any) { fmt.Println(yellow(" !") + " " + fmt.Sprintf(format, a...)) }
func okay(format string, a ...any) { fmt.Println(green(" ✓") + " " + fmt.Sprintf(format, a...)) }
func fail(format string, a ...any) {
	fmt.Fprintln(os.Stderr, red("error:")+" "+fmt.Sprintf(format, a...))
}

func heading(title string) {
	rule := dim(strings.Repeat("═", width()))
	fmt.Printf("%s\n %s\n%s\n", rule, bold(title), rule)
}

// table prints rows under a header. The widest flexible column is shortened
// when the terminal is too narrow.
func table(head []string, rows [][]string) {
	w := make([]int, len(head))
	for i, h := range head {
		w[i] = visLen(h)
	}
	for _, r := range rows {
		for i, c := range r {
			w[i] = max(w[i], visLen(c))
		}
	}
	total := 1
	for _, n := range w {
		total += n + 3
	}
	for total > width()+3 {
		big := 0
		for i := range w {
			if w[i] > w[big] {
				big = i
			}
		}
		if w[big] <= 8 {
			break
		}
		w[big]--
		total--
	}
	line := func(cells []string, style func(string) string) {
		var b strings.Builder
		for i, c := range cells {
			if visLen(c) > w[i] {
				c = trunc(ansiRe.ReplaceAllString(c, ""), w[i])
			}
			if style != nil {
				c = style(c)
			}
			if i < len(cells)-1 {
				c = pad(c, w[i]) + "   "
			}
			b.WriteString(c)
		}
		fmt.Println(" " + strings.TrimRight(b.String(), " "))
	}
	line(head, bold)
	for _, r := range rows {
		line(r, nil)
	}
}

func kv(key, val string) {
	const k = 16
	lines := wrap(val, width()-k-3)
	if len(lines) == 0 {
		return
	}
	fmt.Println(" " + pad(bold(key), k) + " " + lines[0])
	for _, l := range lines[1:] {
		fmt.Println(strings.Repeat(" ", k+2) + l)
	}
}

func human(n int64) string {
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	f, u := float64(n), 0
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	for f >= 1024 && u < len(units)-1 {
		f /= 1024
		u++
	}
	if u == 0 {
		return fmt.Sprintf("%s%d B", sign, n)
	}
	return fmt.Sprintf("%s%.1f %s", sign, f, units[u])
}

func count(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	}
	return strconv.Itoa(n)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func readLine() (string, error) {
	s, err := stdin.ReadString('\n')
	if err != nil && s == "" {
		fmt.Println()
		if err == io.EOF {
			return "", errCancel
		}
		return "", err
	}
	return strings.TrimSpace(s), nil
}

func confirm(q string, def bool) bool {
	hint := "[Y/n]"
	if !def {
		hint = "[y/N]"
	}
	if opt.yes {
		say("%s %s y", q, hint)
		return true
	}
	for {
		fmt.Printf("%s %s %s ", blue("::"), bold(q), hint)
		s, err := readLine()
		if err != nil {
			return false
		}
		switch strings.ToLower(s) {
		case "":
			return def
		case "y", "yes":
			return true
		case "n", "no":
			return false
		}
	}
}

// parseSelection understands Paru's menu syntax: "1 2 3", "1-3" and "^4".
func parseSelection(s string, n int) ([]int, error) {
	in, ex := map[int]bool{}, map[int]bool{}
	any := false
	for _, t := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' }) {
		set := in
		body := t
		if strings.HasPrefix(t, "^") {
			set, body = ex, t[1:]
		} else {
			any = true
		}
		lo, hi, isRange := strings.Cut(body, "-")
		a, err := strconv.Atoi(lo)
		b := a
		if err == nil && isRange {
			b, err = strconv.Atoi(hi)
		}
		if err != nil || a < 1 || b > n || a > b {
			return nil, fmt.Errorf("%q is not a choice between 1 and %d", t, n)
		}
		for i := a; i <= b; i++ {
			set[i] = true
		}
	}
	var out []int
	for i := 1; i <= n; i++ {
		if (in[i] || (!any && len(ex) > 0)) && !ex[i] {
			out = append(out, i)
		}
	}
	return out, nil
}

func ask(q string, n int) ([]int, error) {
	if opt.yes {
		return nil, fmt.Errorf("--yes cannot choose for you: name the source, e.g. brew/NAME")
	}
	say("%s", q)
	for {
		fmt.Print(blue("::") + " ")
		s, err := readLine()
		if err != nil {
			return nil, err
		}
		if s == "" || s == "q" || s == "n" {
			return nil, errCancel
		}
		sel, err := parseSelection(s, n)
		if err == nil && len(sel) > 0 {
			return sel, nil
		}
		if err == nil {
			err = fmt.Errorf("nothing selected")
		}
		warn("%v", err)
	}
}

// spin runs f behind a spinner. status, when set, supplies live text.
func spin(label string, status func() string, f func() error) error {
	if !outTTY {
		if !opt.json {
			fmt.Println(dim(" •") + " " + label)
		}
		return f()
	}
	done := make(chan error, 1)
	go func() { done <- f() }()
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	tick := time.NewTicker(90 * time.Millisecond)
	defer tick.Stop()
	for i := 0; ; i++ {
		text := label
		if status != nil {
			text += " " + status()
		}
		if visLen(text) > width()-4 {
			text = trunc(ansiRe.ReplaceAllString(text, ""), width()-4)
		}
		fmt.Printf("\r\x1b[K %s %s", cyan(string(frames[i%len(frames)])), text)
		select {
		case err := <-done:
			fmt.Print("\r\x1b[K")
			return err
		case <-tick.C:
		}
	}
}

func bar(cur, total int64) string {
	const n = 24
	frac := min(1, float64(cur)/float64(max(total, 1)))
	fill := int(frac * n)
	return fmt.Sprintf("%s%s %3.0f%%  %s / %s", green(strings.Repeat("━", fill)), dim(strings.Repeat("━", n-fill)),
		frac*100, human(min(cur, total)), human(total))
}
