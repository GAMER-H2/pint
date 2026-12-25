package main

import (
	"encoding/gob"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var client = &http.Client{Timeout: 12 * time.Second}

func fetch(url string, hdr ...string) ([]byte, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "pint")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", req.URL.Host, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 32<<20))
}

func contentLength(url string) int64 {
	req, err := http.NewRequest("HEAD", url, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("User-Agent", "pint")
	res, err := client.Do(req)
	if err != nil {
		return 0
	}
	res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength < 0 || strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		return 0
	}
	return res.ContentLength
}

// Size of a package. Zero means unknown.
type Size struct {
	Download, Installed int64
	Estimate            bool // Installed is a guess
	Source              bool // must be compiled here
}

func sizeOf(p *Pkg) (s Size) {
	switch {
	case p.Kind == Brew && p.Digest != "":
		name := strings.ReplaceAll(strings.ReplaceAll(p.Name, "@", "/"), "+", "x")
		b, err := fetch("https://ghcr.io/v2/homebrew/core/"+name+"/manifests/sha256:"+p.Digest,
			"Authorization", "Bearer QQ==", "Accept", "application/vnd.oci.image.manifest.v1+json")
		var m struct {
			Annotations map[string]string `json:"annotations"`
		}
		if err == nil && json.Unmarshal(b, &m) == nil {
			s.Download, _ = strconv.ParseInt(m.Annotations["sh.brew.bottle.size"], 10, 64)
			s.Installed, _ = strconv.ParseInt(m.Annotations["sh.brew.bottle.installed_size"], 10, 64)
		}
	case p.Kind == Brew:
		s.Source = p.NoBottle
	case p.Kind == Cask && p.URL != "":
		s.Download = contentLength(p.URL)
		s.Installed, s.Estimate = s.Download*5/2, true
	case p.Kind == Port:
		s.Source = true
		for _, u := range p.archives() {
			if n := contentLength(u); n > 0 {
				return Size{Download: n, Installed: n * 4, Estimate: true}
			}
		}
	}
	return
}

// sizes looks up many packages at once. progress is called as each finishes.
func sizes(pkgs []*Pkg, progress func(n int)) map[key]Size {
	out := map[key]Size{}
	findPort().defaultVariants(pkgs)
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 12)
	for _, p := range pkgs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			s := sizeOf(p)
			<-slots
			mu.Lock()
			out[p.key()] = s
			if progress != nil {
				progress(len(out))
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// popularity is Homebrew's public 30-day install count, refreshed weekly.
func popularity() map[string]int {
	path := filepath.Join(cacheDir(), "popularity.gob")
	m := map[string]int{}
	if f, err := os.Open(path); err == nil {
		_ = gob.NewDecoder(f).Decode(&m)
		st, _ := f.Stat()
		f.Close()
		if len(m) > 0 && time.Since(st.ModTime()) < 7*24*time.Hour {
			return m
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	fresh := map[string]int{}
	ok := 0
	for _, k := range [][2]string{{"install-on-request", "brew/"}, {"cask-install", "cask/"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := fetch("https://formulae.brew.sh/api/analytics/" + k[0] + "/30d.json")
			var v struct {
				Items []struct {
					Formula string `json:"formula"`
					Cask    string `json:"cask"`
					Count   string `json:"count"`
				} `json:"items"`
			}
			if err != nil || json.Unmarshal(b, &v) != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			ok++
			for _, i := range v.Items {
				n, _ := strconv.Atoi(strings.ReplaceAll(i.Count, ",", ""))
				name, _, _ := strings.Cut(i.Formula+i.Cask, " ") // drop "--HEAD"
				fresh[k[1]+name] += n
			}
		}()
	}
	wg.Wait()
	if ok < 2 {
		return m // offline: stale counts are better than none
	}
	writeAtomic(path, func(f *os.File) error { return gob.NewEncoder(f).Encode(fresh) })
	return fresh
}

func (p *Pkg) installs(pop map[string]int) int {
	if p.Kind == Port {
		return 0
	}
	return pop[p.Kind.String()+"/"+p.arg()]
}

type Post struct {
	From, ID, Title, Link, Text string
	When                        time.Time
}

var (
	tagRe  = regexp.MustCompile(`(?s)<[^>]*>`)
	sentRe = regexp.MustCompile(`[.!?]\s`)
)

func parseFeed(from string, b []byte) (out []Post) {
	var feed struct {
		Entries []struct {
			ID    string `xml:"id"`
			Title string `xml:"title"`
			Links []struct {
				Href string `xml:"href,attr"`
			} `xml:"link"`
			Published string `xml:"published"`
			Summary   string `xml:"summary"`
			Content   string `xml:"content"`
		} `xml:"entry"`
	}
	if xml.Unmarshal(b, &feed) != nil {
		return nil
	}
	for _, e := range feed.Entries {
		p := Post{From: from, ID: e.ID, Title: clean(html.UnescapeString(e.Title))}
		if len(e.Links) > 0 {
			p.Link = clean(e.Links[0].Href)
		}
		p.When, _ = time.Parse(time.RFC3339, e.Published)
		text := e.Summary
		if text == "" {
			text = e.Content
		}
		text = strings.Join(strings.Fields(clean(html.UnescapeString(tagRe.ReplaceAllString(text, " ")))), " ")
		// the first two sentences are enough to decide whether to read on
		if m := sentRe.FindAllStringIndex(text, 2); len(m) == 2 {
			text = text[:m[1][0]+1]
		}
		p.Text = trunc(text, 320)
		out = append(out, p)
	}
	return
}

func news(brew, port bool) (out []Post, errs []string) {
	feeds := [][2]string{}
	if brew {
		feeds = append(feeds, [2]string{"Homebrew", "https://brew.sh/atom.xml"})
	}
	if port {
		feeds = append(feeds, [2]string{"MacPorts", "https://www.macports.org/feed.xml"})
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, f := range feeds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := fetch(f[1])
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, f[0]+" news")
				return
			}
			out = append(out, parseFeed(f[0], b)...)
		}()
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].When.After(out[j].When) })
	return
}

type Issue struct {
	Title, Link string
	Name        string
}

// mentions reports whether title names the package as a whole word.
func mentions(title, name string) bool {
	re, err := regexp.Compile(`(?i)(^|[^\w@./+-])` + regexp.QuoteMeta(name) + `($|[^\w@/+-])`)
	if err != nil {
		return false
	}
	// very short names are ordinary words in prose; only trust them up front
	if len(name) < 4 {
		return re.MatchString(strings.SplitN(title, " ", 2)[0])
	}
	return re.MatchString(title)
}

// openIssues finds open reports in Homebrew's trackers about these packages.
func openIssues(ups []*Upgrade) (out []Issue, errs []string) {
	repos := map[Kind]string{Brew: "homebrew-core", Cask: "homebrew-cask"}
	for k, repo := range repos {
		var names []string
		for _, u := range ups {
			if u.Kind == k && u.Tap == "" {
				names = append(names, u.Name)
			}
		}
		if len(names) == 0 {
			continue
		}
		q := url.QueryEscape("repo:Homebrew/" + repo + " is:issue is:open")
		b, err := fetch("https://api.github.com/search/issues?per_page=100&sort=updated&q=" + q)
		var v struct {
			Items []struct {
				Title string `json:"title"`
				URL   string `json:"html_url"`
			} `json:"items"`
		}
		if err != nil || json.Unmarshal(b, &v) != nil {
			errs = append(errs, "open issues in "+repo)
			continue
		}
		for _, i := range v.Items {
			for _, n := range names {
				if mentions(i.Title, n) {
					out = append(out, Issue{clean(i.Title), clean(i.URL), n})
					break
				}
			}
		}
	}
	return
}
