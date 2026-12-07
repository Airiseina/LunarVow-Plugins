package briefing

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/http/httpproxy"
)

type Candidate struct {
	ID         int       `json:"id"`
	Title      string    `json:"title"`
	URL        string    `json:"url"`
	Source     string    `json:"source"`
	Section    string    `json:"section"`
	Topic      string    `json:"topic,omitempty"`
	Excerpt    string    `json:"excerpt,omitempty"`
	FirstParty bool      `json:"first_party"`
	Published  time.Time `json:"published,omitempty"`
	Images     []string  `json:"-"`
}

func Clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
func HTTPClient(proxy, noProxy string) (*http.Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 12
	tr.MaxIdleConnsPerHost = 4
	tr.ResponseHeaderTimeout = 90 * time.Second
	pf := (&httpproxy.Config{HTTPProxy: proxy, HTTPSProxy: proxy, NoProxy: noProxy}).ProxyFunc()
	tr.Proxy = func(r *http.Request) (*url.URL, error) { return pf(r.URL) }
	if proxy != "" {
		u, e := url.Parse(proxy)
		if e != nil || u.Hostname() == "" {
			return nil, errors.New("代理地址无效")
		}
	}
	return &http.Client{Transport: tr, Timeout: 90 * time.Second}, nil
}
func get(ctx context.Context, h *http.Client, raw string, cap int, headers map[string]string, prefix bool) ([]byte, error) {
	if !ValidURL(raw) {
		return nil, errors.New("HTTP 地址无效")
	}
	q, e := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if e != nil {
		return nil, errors.New("请求创建失败")
	}
	q.Header.Set("User-Agent", "LunarVow-Briefing/3.0")
	for k, v := range headers {
		q.Header.Set(k, v)
	}
	res, e := h.Do(q)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("网络请求失败")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("信源 HTTP %d", res.StatusCode)
	}
	n := cap + 1
	if prefix {
		n = cap
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, int64(n)))
	if e != nil {
		return nil, errors.New("读取响应失败")
	}
	if len(b) > cap {
		return nil, errors.New("响应超过大小上限")
	}
	return b, nil
}
func parseDate(s string) time.Time {
	for _, layout := range []string{
		time.RFC3339Nano, time.RFC1123Z, time.RFC1123,
		"Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST",
		"2 Jan 2006 15:04:05 -0700", "2 Jan 2006 15:04:05 MST",
		time.RFC822Z, time.RFC822, "2006-01-02 15:04:05", "2006-01-02",
	} {
		if t, e := time.Parse(layout, strings.TrimSpace(s)); e == nil {
			return t
		}
	}
	if n, e := strconv.ParseInt(s, 10, 64); e == nil {
		if n > 1e12 {
			n /= 1000
		}
		return time.Unix(n, 0)
	}
	return time.Time{}
}

type xmlLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Text string `xml:",chardata"`
}
type xmlItem struct {
	Title       string    `xml:"title"`
	Links       []xmlLink `xml:"link"`
	Description string    `xml:"description"`
	Summary     string    `xml:"summary"`
	Content     string    `xml:"content"`
	PubDate     string    `xml:"pubDate"`
	Published   string    `xml:"published"`
	Updated     string    `xml:"updated"`
}

func ParseFeed(b []byte, s Source) ([]Candidate, error) {
	// encoding/xml has no external entity resolver and rejects unknown entity references.
	var doc struct {
		Channel struct {
			Items []xmlItem `xml:"item"`
		} `xml:"channel"`
		Entries []xmlItem `xml:"entry"`
	}
	if xml.Unmarshal(b, &doc) != nil {
		return nil, errors.New("RSS/Atom 解析失败")
	}
	items := append(doc.Channel.Items, doc.Entries...)
	out := []Candidate{}
	for _, v := range items {
		link := ""
		for _, l := range v.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				link = l.Href
				if link == "" {
					link = strings.TrimSpace(l.Text)
				}
				if link != "" {
					break
				}
			}
		}
		if !ValidURL(link) || strings.TrimSpace(v.Title) == "" {
			continue
		}
		date := v.PubDate
		if date == "" {
			date = v.Published
		}
		if date == "" {
			date = v.Updated
		}
		text := v.Description + " " + v.Summary + " " + v.Content
		plain, imgs := HTMLText([]byte(text), link)
		out = append(out, Candidate{Title: Clip(v.Title, 300), URL: link, Source: s.Name, Section: s.Topic, Topic: s.Topic, Excerpt: Clip(plain, 1200), Published: parseDate(date), FirstParty: s.FirstParty, Images: imgs})
		if len(out) >= 30 {
			break
		}
	}
	return out, nil
}
func jsonItems(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case map[string]any:
		for _, k := range []string{"data", "items", "results", "web", "news"} {
			if x, ok := t[k]; ok {
				if a := jsonItems(x); a != nil {
					return a
				}
			}
		}
	}
	return nil
}
func stringField(v map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := v[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}
func ParseHot(b []byte, s Source) ([]Candidate, error) {
	var v any
	if json.Unmarshal(b, &v) != nil {
		return nil, errors.New("热榜 JSON 解析失败")
	}
	out := []Candidate{}
	for _, a := range jsonItems(v) {
		m, ok := a.(map[string]any)
		if !ok {
			continue
		}
		link := stringField(m, "url", "mobileUrl", "link")
		title := stringField(m, "title", "name")
		if !ValidURL(link) || title == "" {
			continue
		}
		out = append(out, Candidate{Title: Clip(title, 300), URL: link, Source: s.Name, Section: s.Topic, Topic: s.Topic, Excerpt: Clip(stringField(m, "description", "summary", "desc"), 1200), Published: parseDate(stringField(m, "published", "pubDate", "date")), FirstParty: s.FirstParty})
		if len(out) >= 30 {
			break
		}
	}
	return out, nil
}
func HTMLText(b []byte, base string) (string, []string) {
	z := html.NewTokenizer(strings.NewReader(string(b)))
	var text strings.Builder
	imgs := []string{}
	skip := 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		t := z.Token()
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			if t.Data == "script" || t.Data == "style" || t.Data == "noscript" {
				skip++
			}
			if skip > 0 {
				continue
			}
			if t.Data == "img" || t.Data == "meta" {
				raw := ""
				og := false
				for _, a := range t.Attr {
					if a.Key == "src" {
						raw = a.Val
					}
					if a.Key == "content" && t.Data == "meta" {
						raw = a.Val
					}
					if a.Key == "property" && a.Val == "og:image" {
						og = true
					}
				}
				if t.Data == "img" || og {
					u, e := url.Parse(base)
					v, er := url.Parse(raw)
					if e == nil && er == nil && raw != "" {
						s := u.ResolveReference(v).String()
						if ValidURL(s) && len(imgs) < 8 {
							imgs = append(imgs, s)
						}
					}
				}
			}
			if t.Data == "p" || t.Data == "br" || t.Data == "div" {
				text.WriteByte(' ')
			}
		case html.EndTagToken:
			if (t.Data == "script" || t.Data == "style" || t.Data == "noscript") && skip > 0 {
				skip--
			}
			text.WriteByte(' ')
		case html.TextToken:
			if skip == 0 {
				text.WriteString(t.Data)
				text.WriteByte(' ')
			}
		}
	}
	return Clip(strings.Join(strings.Fields(text.String()), " "), 1200), imgs
}
func FetchSource(ctx context.Context, h *http.Client, s Source) ([]Candidate, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	b, e := get(ctx, h, s.URL, 512<<10, nil, false)
	if e != nil {
		return nil, e
	}
	if s.Kind == "rss" {
		return ParseFeed(b, s)
	}
	return ParseHot(b, s)
}
func Article(ctx context.Context, h *http.Client, c Candidate) Candidate {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	b, e := get(ctx, h, c.URL, 256<<10, nil, true)
	if e != nil {
		return c
	}
	text, imgs := HTMLText(b, c.URL)
	if text != "" {
		c.Excerpt = text
	}
	c.Images = append(c.Images, imgs...)
	return c
}
func parallel(ctx context.Context, n int, fn func(int)) {
	var wg sync.WaitGroup
	jobs := make(chan int)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				fn(i)
			}
		}()
	}
	for i := 0; i < n; i++ {
		select {
		case jobs <- i:
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return
		}
	}
	close(jobs)
	wg.Wait()
}
func RoundRobin(groups [][]Candidate, limit int) []Candidate {
	out := []Candidate{}
	for i := 0; len(out) < limit; i++ {
		added := false
		for _, g := range groups {
			if i < len(g) {
				out = append(out, g[i])
				added = true
				if len(out) >= limit {
					break
				}
			}
		}
		if !added {
			break
		}
	}
	return out
}
func (a *App) resolve(s Source) Source {
	if s.Kind == "newsnow" || s.Kind == "trendradar_hot" {
		s.URL = a.Env.NewsNow
		u, e := url.Parse(s.URL)
		if e == nil {
			q := u.Query()
			q.Set("id", s.Platform)
			u.RawQuery = q.Encode()
			s.URL = u.String()
		}
	}
	return s
}
func (a *App) collect(ctx context.Context, cfg Config) []Candidate {
	return a.collectCandidates(ctx, cfg, true)
}
func (a *App) collectCandidates(ctx context.Context, cfg Config, excludeDelivered bool) []Candidate {
	secs := Sections(cfg, a.Pool, a.Hot)
	sources := []Source{}
	index := map[string]int{}
	perSection := [][]int{}
	for _, sec := range secs {
		ids := []int{}
		for _, s := range sec.Sources {
			if !active(s.Enabled) || s.IsX && (!cfg.EnableXSources || strings.HasSuffix(s.URL, "/list/")) {
				continue
			}
			s = a.resolve(s)
			key := s.Kind + ":" + s.URL
			idx, ok := index[key]
			if !ok {
				idx = len(sources)
				index[key] = idx
				sources = append(sources, s)
			}
			ids = append(ids, idx)
		}
		perSection = append(perSection, ids)
	}
	if !a.Hot && a.Env.SearchURL != "" {
		var topics []string
		_ = json.Unmarshal(cfg.Topics, &topics)
		for _, topic := range topics[:min(6, len(topics))] {
			sources = append(sources, Source{Name: "搜索", Kind: "search", URL: a.Env.SearchURL, Topic: topic})
		}
	}
	results := make([][]Candidate, len(sources))
	parallel(ctx, len(sources), func(i int) {
		s := sources[i]
		if s.IsX {
			ok, e := a.State.ReserveX(s.URL, time.Now())
			if e != nil || !ok {
				return
			}
		}
		var items []Candidate
		var e error
		if s.Kind == "search" {
			u, er := url.Parse(s.URL)
			if er != nil {
				return
			}
			q := u.Query()
			q.Set("q", s.Topic)
			q.Set("count", "8")
			q.Set("freshness", "pd")
			u.RawQuery = q.Encode()
			headers := map[string]string{}
			if a.Env.SearchKey != "" {
				if a.Env.SearchProvider == "brave" {
					headers["X-Subscription-Token"] = a.Env.SearchKey
				} else {
					headers["Authorization"] = "Bearer " + a.Env.SearchKey
				}
			}
			sub, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			var b []byte
			b, e = get(sub, a.Web, u.String(), 512<<10, headers, false)
			if e == nil {
				items, e = ParseHot(b, s)
			}
		} else {
			items, e = FetchSource(ctx, a.Web, s)
		}
		if e != nil {
			a.Log.Warn("跳过不可用信源", "index", i)
			return
		}
		out := []Candidate{}
		for _, it := range items {
			age := s.MaxAgeHours
			if s.Kind == "rss" && age <= 0 {
				age = 72
			}
			if age > 0 && (it.Published.IsZero() || time.Since(it.Published) > time.Duration(age)*time.Hour) {
				continue
			}
			out = append(out, it)
			limit := 30
			if a.Hot {
				limit = a.Pool.Settings.PerSourceLimit
			}
			if len(out) >= limit {
				break
			}
		}
		results[i] = out
	})
	groups := [][]Candidate{}
	for i, sec := range secs {
		sg := [][]Candidate{}
		for _, j := range perSection[i] {
			items := []Candidate{}
			for _, it := range results[j] {
				it.Section = sec.Name
				if MatchKeywords(it.Title+" "+it.Excerpt, sec.Keywords) {
					items = append(items, it)
				}
			}
			sg = append(sg, items)
		}
		groups = append(groups, RoundRobin(sg, 80))
	}
	if !a.Hot {
		groups = results
		for i := range groups {
			for j := range groups[i] {
				groups[i][j].Section = "资讯"
			}
		}
	}
	limit := 80
	if a.Hot {
		limit = a.Pool.Settings.MaxCandidates
	}
	items := RoundRobin(groups, limit)
	out := []Candidate{}
	seen := map[string]bool{}
	d := a.State.Snapshot()
	for _, it := range items {
		key := it.Section + ":" + CanonicalURL(it.URL)
		if seen[key] || (excludeDelivered && Delivered(it, d, time.Now())) {
			continue
		}
		seen[key] = true
		it.ID = len(out) + 1
		out = append(out, it)
	}
	return out
}
func (a *App) TestSources(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	cfg := a.State.Snapshot().Config
	sources := cfg.Sources
	if a.Hot {
		sources = nil
		seen := map[string]bool{}
		for _, sec := range Sections(cfg, a.Pool, true) {
			for _, src := range sec.Sources {
				src = a.resolve(src)
				if !active(src.Enabled) || seen[src.URL] || src.IsX && (!cfg.EnableXSources || strings.HasSuffix(src.URL, "/list/")) {
					continue
				}
				seen[src.URL] = true
				sources = append(sources, src)
			}
		}
	}
	result := make([]string, len(sources))
	for i := range result {
		result[i] = "超时"
	}
	parallel(ctx, len(sources), func(i int) {
		if !active(sources[i].Enabled) {
			result[i] = "已停用"
			return
		}
		if sources[i].IsX {
			ok, e := a.State.ReserveX(sources[i].URL, time.Now())
			if e != nil || !ok {
				result[i] = "配额已用完"
				return
			}
		}
		_, e := FetchSource(ctx, a.Web, sources[i])
		if ctx.Err() != nil {
			result[i] = "超时"
		} else if errors.Is(e, context.DeadlineExceeded) {
			result[i] = "超时"
		} else if e != nil {
			result[i] = "失败"
		} else {
			result[i] = "正常"
		}
	})
	lines := []string{}
	for i, v := range result {
		lines = append(lines, fmt.Sprintf("信源 %d：%s", i+1, v))
	}
	return strings.Join(lines, "；")
}
