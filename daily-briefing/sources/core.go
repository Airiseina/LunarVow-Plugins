// Package sources contains HTTP-only adapters, based on newsnext/newsnow (MIT).
// Reference: a9e1fc04febbf0c5c6388a43e37156478d0c2f0b. See ../licenses/newsnow-MIT.txt.
package sources

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

type Item struct {
	Title, URL, Text string
	Images           []string
	Published        time.Time
}
type Meta struct {
	ID, Name, Group                     string
	Interval                            time.Duration
	NeedsOverseasProxy, OptionalAntiBot bool
}
type definition struct {
	Meta
	endpoint, format, rows, link string
	html                         htmlSpec
}
type Options struct {
	Refresh                                 bool
	Client                                  *http.Client
	WeiboCookie, ProductHuntToken, CacheKey string
	Now                                     time.Time
}
type cached struct {
	items []Item
	at    time.Time
}
type flight struct {
	done  chan struct{}
	items []Item
	err   error
}
type Registry struct {
	mu      sync.Mutex
	cache   map[string]cached
	flights map[string]*flight
	slots   chan struct{}
	Now     func() time.Time
}

func NewRegistry() *Registry {
	return &Registry{cache: map[string]cached{}, flights: map[string]*flight{}, slots: make(chan struct{}, 6), Now: time.Now}
}
func clone(items []Item) []Item {
	out := append([]Item{}, items...)
	for i := range out {
		out[i].Images = append([]string{}, out[i].Images...)
	}
	return out
}
func (r *Registry) WithSlot(ctx context.Context, fn func(context.Context) error) error {
	select {
	case r.slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-r.slots }()
	sub, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return fn(sub)
}
func (r *Registry) Cached(ctx context.Context, key string, interval time.Duration, load func(context.Context) ([]Item, error)) ([]Item, error) {
	r.mu.Lock()
	old, has := r.cache[key]
	now := r.Now()
	if has && now.Sub(old.at) < interval {
		r.mu.Unlock()
		return clone(old.items), nil
	}
	if current, ok := r.flights[key]; ok {
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			if has && now.Sub(old.at) <= 2*time.Hour {
				return clone(old.items), nil
			}
			return nil, ctx.Err()
		case <-current.done:
			return clone(current.items), current.err
		}
	}
	current := &flight{done: make(chan struct{})}
	r.flights[key] = current
	r.mu.Unlock()
	var items []Item
	err := r.WithSlot(ctx, func(sub context.Context) error {
		var e error
		items, e = load(sub)
		if e == nil && len(items) == 0 {
			e = errors.New("信源为空或返回挑战页")
		}
		return e
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		if len(r.cache) >= 256 {
			oldestKey := ""
			var oldest time.Time
			for k, v := range r.cache {
				if oldestKey == "" || v.at.Before(oldest) {
					oldestKey, oldest = k, v.at
				}
			}
			delete(r.cache, oldestKey)
		}
		r.cache[key] = cached{clone(items), r.Now()}
	} else if has && r.Now().Sub(old.at) <= 2*time.Hour {
		items = old.items
		err = nil
	}
	current.items, current.err = clone(items), err
	delete(r.flights, key)
	close(current.done)
	return clone(items), err
}
func (r *Registry) Fetch(ctx context.Context, id string, o Options) ([]Item, error) {
	d, ok := definitions[id]
	if !ok {
		return nil, errors.New("未知信源")
	}
	if o.Client == nil {
		o.Client = &http.Client{Timeout: 5 * time.Second}
	}
	key := fmt.Sprintf("%s:%x", id, sha256.Sum256([]byte(o.CacheKey+"\x00"+o.WeiboCookie+"\x00"+o.ProductHuntToken)))
	interval := d.Interval
	if o.Refresh {
		interval = 0
	}
	return r.Cached(ctx, key, interval, func(sub context.Context) ([]Item, error) {
		if o.Now.IsZero() {
			o.Now = r.Now()
		}
		return d.fetch(sub, o)
	})
}
func Catalog() []Meta {
	out := []Meta{}
	for _, id := range catalogOrder {
		out = append(out, definitions[id].Meta)
	}
	return out
}
func Lookup(id string) (Meta, bool) { d, ok := definitions[id]; return d.Meta, ok }
func valid(s string) bool {
	u, e := url.Parse(s)
	return e == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}
func absolute(base, raw string) string {
	b, e := url.Parse(base)
	v, er := url.Parse(strings.TrimSpace(raw))
	if e != nil || er != nil || raw == "" {
		return ""
	}
	s := b.ResolveReference(v).String()
	if !valid(s) || len(s) > 4096 {
		return ""
	}
	return s
}
func clip(s string, n int) string {
	v := []rune(strings.TrimSpace(s))
	if len(v) > n {
		return string(v[:n])
	}
	return string(v)
}
func request(ctx context.Context, h *http.Client, method, raw string, body io.Reader, headers map[string]string) ([]byte, error) {
	if !valid(raw) {
		return nil, errors.New("信源地址无效")
	}
	q, e := http.NewRequestWithContext(ctx, method, raw, body)
	if e != nil {
		return nil, errors.New("请求创建失败")
	}
	q.Header.Set("User-Agent", "Mozilla/5.0 LunarVowDailyBriefing/3.0")
	q.Header.Set("Accept", "application/json,text/html,application/rss+xml,*/*")
	for k, v := range headers {
		q.Header.Set(k, v)
	}
	res, e := h.Do(q)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("信源连接失败")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("信源 HTTP %d", res.StatusCode)
	}
	rawBody, e := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
	if e != nil {
		return nil, errors.New("信源读取失败")
	}
	if len(rawBody) > 4<<20 {
		return nil, errors.New("信源超过 4 MiB")
	}
	return rawBody, nil
}
func get(ctx context.Context, o Options, raw string, headers map[string]string) ([]byte, error) {
	return request(ctx, o.Client, "GET", raw, nil, headers)
}
func feed(raw []byte, base string) ([]Item, error) {
	type link struct {
		Href string `xml:"href,attr"`
		Rel  string `xml:"rel,attr"`
		Text string `xml:",chardata"`
	}
	type entry struct {
		Title       string `xml:"title"`
		Links       []link `xml:"link"`
		Description string `xml:"description"`
		Summary     string `xml:"summary"`
		Content     string `xml:"content"`
		PubDate     string `xml:"pubDate"`
		Updated     string `xml:"updated"`
	}
	var doc struct {
		Channel struct {
			Items []entry `xml:"item"`
		} `xml:"channel"`
		Entries []entry `xml:"entry"`
	}
	if xml.Unmarshal(raw, &doc) != nil {
		return nil, errors.New("RSS/Atom 无效")
	}
	out := []Item{}
	for _, x := range append(doc.Channel.Items, doc.Entries...) {
		u := ""
		for _, l := range x.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				v := l.Href
				if v == "" {
					v = l.Text
				}
				u = absolute(base, v)
				if u != "" {
					break
				}
			}
		}
		if u == "" || x.Title == "" {
			continue
		}
		txt, imgs := htmlText(x.Description+" "+x.Summary+" "+x.Content, u)
		out = append(out, Item{Title: clip(x.Title, 300), URL: u, Text: clip(txt, 2000), Images: imgs, Published: date(x.PubDate, x.Updated)})
		if len(out) == 30 {
			break
		}
	}
	return out, nil
}
func date(values ...string) time.Time {
	for _, v := range values {
		for _, layout := range []string{time.RFC3339, time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "2006-01-02 15:04:05"} {
			if t, e := time.Parse(layout, v); e == nil {
				return t
			}
		}
	}
	return time.Time{}
}
func text(n *html.Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.ElementNode && (x.Data == "script" || x.Data == "style" || x.Data == "noscript" || x.Data == "nav" || x.Data == "header" || x.Data == "footer" || x.Data == "aside" || x.Data == "svg") {
			return
		}
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
			b.WriteByte(' ')
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}
func attr(n *html.Node, key string) string {
	if n != nil {
		for _, a := range n.Attr {
			if a.Key == key {
				return a.Val
			}
		}
	}
	return ""
}
func match(n *html.Node, s string) bool {
	if n.Type != html.ElementNode {
		return false
	}
	if strings.HasPrefix(s, "#") {
		return attr(n, "id") == s[1:]
	}
	parts := strings.Split(s, ".")
	if parts[0] != "" && parts[0] != "*" && parts[0] != n.Data {
		return false
	}
	for _, c := range parts[1:] {
		has := false
		for _, v := range strings.Fields(attr(n, "class")) {
			has = has || v == c
		}
		if !has {
			return false
		}
	}
	return true
}
func query(root *html.Node, selector string) []*html.Node {
	if root == nil || selector == "" {
		return nil
	}
	parts := strings.Fields(selector)
	out := []*html.Node{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if match(n, parts[len(parts)-1]) {
			p := n.Parent
			ok := true
			for i := len(parts) - 2; i >= 0; i-- {
				for p != nil && !match(p, parts[i]) {
					p = p.Parent
				}
				if p == nil {
					ok = false
					break
				}
				p = p.Parent
			}
			if ok {
				out = append(out, n)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}
func first(n *html.Node, s string) *html.Node {
	a := query(n, s)
	if len(a) > 0 {
		return a[0]
	}
	return nil
}
func usableImage(base, raw string) string {
	u := absolute(base, raw)
	lower := strings.ToLower(u)
	for _, bad := range []string{"favicon", "/icon", "avatar", "pixel", "spacer", "1x1"} {
		if strings.Contains(lower, bad) {
			return ""
		}
	}
	return u
}
func htmlText(raw, base string) (string, []string) {
	doc, e := html.Parse(strings.NewReader(raw))
	if e != nil {
		return "", nil
	}
	body := doc
	if nodes := query(doc, "body"); len(nodes) > 0 {
		body = nodes[0]
	}
	for _, tag := range []string{"article", "main"} {
		found := false
		for _, node := range query(doc, tag) {
			if len([]rune(text(node))) >= 80 {
				body = node
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	imgs := []string{}
	for _, m := range query(doc, "meta") {
		if attr(m, "property") == "og:image" || attr(m, "name") == "twitter:image" {
			if u := usableImage(base, attr(m, "content")); u != "" {
				imgs = append(imgs, u)
			}
		}
	}
	for _, im := range query(body, "img") {
		if attr(im, "width") == "1" || attr(im, "height") == "1" {
			continue
		}
		u := usableImage(base, attr(im, "src"))
		if u == "" {
			u = usableImage(base, attr(im, "data-src"))
		}
		if u != "" {
			imgs = append(imgs, u)
		}
		if len(imgs) >= 6 {
			break
		}
	}
	return clip(text(body), 2000), imgs
}
func value(x any, path string) any {
	if m, ok := x.(map[string]any); ok {
		if v, ok := m[path]; ok {
			return v
		}
	}
	for _, part := range strings.Split(path, ".") {
		switch m := x.(type) {
		case map[string]any:
			x = m[part]
		case []any:
			if part == "0" && len(m) > 0 {
				x = m[0]
			} else {
				return nil
			}
		default:
			return nil
		}
	}
	return x
}
func str(x any, paths ...string) string {
	for _, p := range paths {
		v := value(x, p)
		switch t := v.(type) {
		case string:
			if t != "" {
				return t
			}
		case json.Number:
			return t.String()
		case float64:
			return fmt.Sprintf("%.0f", t)
		}
	}
	return ""
}
func rows(x any, path string) []any {
	if path == "" {
		if a, ok := x.([]any); ok {
			return a
		}
		return nil
	}
	parts := strings.SplitN(path, ".", 2)
	if parts[0] == "*" {
		out := []any{}
		if a, ok := x.([]any); ok {
			for _, v := range a {
				if len(parts) == 1 {
					out = append(out, v)
				} else {
					out = append(out, rows(v, parts[1])...)
				}
			}
		}
		return out
	}
	v := value(x, parts[0])
	if len(parts) == 1 {
		a, _ := v.([]any)
		return a
	}
	return rows(v, parts[1])
}

// ExtractHTML is also used for bounded article enrichment.
func ExtractHTML(raw []byte, base string) (string, []string) { return htmlText(string(raw), base) }
func NormalizeImage(base, raw string) string                 { return usableImage(base, raw) }
