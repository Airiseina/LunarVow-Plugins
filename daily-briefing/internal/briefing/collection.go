package briefing

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	builtin "github.com/Airiseina/local-plugins/daily-briefing/sources"
)

func overseas(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil {
		return false
	}
	h := u.Hostname()
	for _, domain := range []string{"github.com", "github.blog", "githubusercontent.com", "ycombinator.com", "hnrss.org", "producthunt.com", "steampowered.com", "openai.com", "huggingface.co", "google.com", "blog.google", "x.com", "twitter.com", "sputniknews.cn", "kaopunews.com", "v2ex.com"} {
		if h == domain || strings.HasSuffix(h, "."+domain) {
			return true
		}
	}
	return false
}
func (a *App) webFor(c Config, raw string, foreign bool) *http.Client {
	proxy := c.HTTPProxy
	if proxy == "" {
		proxy = os.Getenv("BRIEFING_HTTP_PROXY")
	}
	if foreign || overseas(raw) {
		if c.OverseasProxy != "" {
			proxy = c.OverseasProxy
		}
	}
	bypass := c.NoProxy
	if bypass == "" {
		bypass = os.Getenv("NO_PROXY")
	}
	if proxy == os.Getenv("BRIEFING_HTTP_PROXY") && bypass == os.Getenv("NO_PROXY") {
		return a.Web
	}
	key := proxy + "\x00" + bypass
	a.netMu.Lock()
	defer a.netMu.Unlock()
	if h := a.networks[key]; h != nil {
		return h
	}
	h, e := HTTPClient(proxy, bypass)
	if e != nil {
		return a.Web
	}
	if len(a.networks) >= 8 {
		for _, old := range a.networks {
			old.CloseIdleConnections()
		}
		a.networks = map[string]*http.Client{}
	}
	a.networks[key] = h
	return h
}
func (a *App) article(ctx context.Context, c Candidate, cfg Config) Candidate {
	var out = c
	_ = a.Registry.WithSlot(ctx, func(sub context.Context) error { out = Article(sub, a.webFor(cfg, c.URL, c.Overseas), c); return nil })
	return out
}

type sourceJob struct {
	ID, Name, Section string
	Source            Source
	Foreign, Optional bool
}

func (a *App) jobs(c Config) []sourceJob {
	out := []sourceJob{}
	for _, ids := range [][]string{c.Tech, c.China, c.Finance, c.Media, c.World, c.Optional} {
		for _, id := range ids {
			if m, ok := builtin.Lookup(id); ok {
				out = append(out, sourceJob{ID: id, Name: m.Name, Section: map[string]string{"tech": "科技与开发", "china": "综合热榜", "finance": "财经快讯", "media": "娱乐影音与体育", "world": "国际资讯", "optional": "可选平台"}[m.Group], Foreign: m.NeedsOverseasProxy, Optional: m.OptionalAntiBot})
			}
		}
	}
	for _, section := range Sections(c, a.Pool, a.Hot) {
		for _, s := range section.Sources {
			if active(s.Enabled) && !s.IsX {
				out = append(out, sourceJob{Name: s.Name, Section: section.Name, Source: s, Foreign: overseas(s.URL)})
			}
		}
	}
	for _, s := range c.CustomSources {
		if active(s.Enabled) {
			out = append(out, sourceJob{Name: s.Name, Section: "资讯", Source: s, Foreign: overseas(s.URL)})
		}
	}
	if c.EnableOfficialAIRSS {
		for _, s := range []Source{{Name: "OpenAI", Kind: "rss", URL: "https://openai.com/news/rss.xml", FirstParty: true}, {Name: "Hugging Face", Kind: "rss", URL: "https://huggingface.co/blog/feed.xml", FirstParty: true}, {Name: "Google AI", Kind: "rss", URL: "https://blog.google/technology/ai/rss/", FirstParty: true}, {Name: "GitHub Blog", Kind: "rss", URL: "https://github.blog/feed/", FirstParty: true}} {
			out = append(out, sourceJob{Name: s.Name, Section: "AI 进展", Source: s, Foreign: true})
		}
	}
	searchURL := c.SearchAPIURL

	if searchURL != "" {
		var topics []string
		_ = json.Unmarshal(c.Topics, &topics)
		for _, topic := range topics[:min(6, len(topics))] {
			out = append(out, sourceJob{Name: "搜索", Section: "资讯", Source: Source{Kind: "search", URL: searchURL, Topic: topic}, Foreign: true})
		}
	}
	return out
}
func (a *App) fetchJob(ctx context.Context, cfg Config, job sourceJob, force ...bool) ([]Candidate, error) {
	if job.ID != "" {
		o := builtin.Options{Refresh: len(force) > 0 && force[0], Client: a.webFor(cfg, "", job.Foreign), WeiboCookie: cfg.WeiboCookie, ProductHuntToken: cfg.ProductHuntToken, CacheKey: cfg.HTTPProxy + "|" + cfg.OverseasProxy + "|" + cfg.NoProxy}
		items, e := a.Registry.Fetch(ctx, job.ID, o)
		out := []Candidate{}
		for _, it := range items {
			out = append(out, Candidate{Title: it.Title, URL: it.URL, Source: job.Name, Section: job.Section, Excerpt: it.Text, Images: it.Images, Published: it.Published, Overseas: job.Foreign})
		}
		return out, e
	}
	s := job.Source
	// Historical YAML platform entries are routed to the built-in adapter, never to NewsNow/RSSHub.
	if s.Kind == "newsnow" || s.Kind == "trendradar_hot" {
		if _, ok := builtin.Lookup(s.Platform); !ok {
			return nil, fmt.Errorf("旧平台配置未匹配内置信源")
		}
		job.ID = s.Platform
		return a.fetchJob(ctx, cfg, job, force...)
	}
	key := fmt.Sprintf("custom:%x", sha256.Sum256([]byte(s.Kind+s.URL+s.Topic+cfg.SearchProvider+cfg.SearchAPIKey+cfg.HTTPProxy+cfg.OverseasProxy+cfg.NoProxy+a.Env.SearchProvider)))
	interval := 2 * time.Minute
	if len(force) > 0 && force[0] {
		interval = 0
	}
	items, e := a.Registry.Cached(ctx, key, interval, func(sub context.Context) ([]builtin.Item, error) {
		h := a.webFor(cfg, s.URL, job.Foreign)
		var rows []Candidate
		var err error
		if s.Kind == "search" {
			u, e := url.Parse(s.URL)
			if e != nil {
				return nil, fmt.Errorf("搜索地址无效")
			}
			q := u.Query()
			q.Set("q", s.Topic)
			q.Set("count", "8")
			q.Set("freshness", "pd")
			u.RawQuery = q.Encode()
			headers := map[string]string{}
			key := cfg.SearchAPIKey

			provider := cfg.SearchProvider

			if key != "" {
				if provider == "brave" {
					headers["X-Subscription-Token"] = key
				} else {
					headers["Authorization"] = "Bearer " + key
				}
			}
			b, e := get(sub, h, u.String(), 512<<10, headers, false)
			err = e
			if e == nil {
				rows, err = ParseHot(b, s)
			}
		} else {
			rows, err = FetchSource(sub, h, s)
		}
		result := []builtin.Item{}
		for _, x := range rows {
			if s.MaxAgeHours > 0 && !x.Published.IsZero() && time.Since(x.Published) > time.Duration(s.MaxAgeHours)*time.Hour {
				continue
			}
			result = append(result, builtin.Item{Title: x.Title, URL: x.URL, Text: x.Excerpt, Images: x.Images, Published: x.Published})
		}
		return result, err
	})
	out := []Candidate{}
	for _, it := range items {
		out = append(out, Candidate{Title: it.Title, URL: it.URL, Source: job.Name, Section: job.Section, Topic: s.Topic, FirstParty: s.FirstParty, Excerpt: it.Text, Images: it.Images, Published: it.Published, Overseas: job.Foreign})
	}
	return out, e
}
func (a *App) collect(ctx context.Context, cfg Config) []Candidate {
	return a.collectCandidates(ctx, cfg, true)
}
func (a *App) collectCandidates(ctx context.Context, cfg Config, excludeDelivered bool) []Candidate {
	jobs := a.jobs(cfg)
	groups := make([][]Candidate, len(jobs))
	parallel(ctx, len(jobs), func(i int) {
		v, e := a.fetchJob(ctx, cfg, jobs[i])
		if e != nil {
			if !jobs[i].Optional {
				a.Log.Warn("信源暂不可用", "index", i)
			}
			return
		}
		groups[i] = v
	})
	if cfg.XEnabled {
		_, _ = builtin.FetchX(ctx, builtin.XOptions{Enabled: true, Proxy: cfg.XProxy, AuthToken: cfg.XAuthToken, CT0: cfg.XCT0, Lists: cfg.XLists, Users: cfg.XUsers})
	}
	out := []Candidate{}
	seen := map[string]bool{}
	disk := a.State.Snapshot()
	for _, it := range RoundRobin(groups, 80) {
		if !ValidURL(it.URL) {
			continue
		}
		key := CanonicalURL(it.URL)
		if seen[key] || (excludeDelivered && Delivered(it, disk, time.Now())) {
			continue
		}
		if a.Hot {
			matched := false
			for _, s := range Sections(cfg, a.Pool, true) {
				if s.Name == it.Section {
					matched = MatchKeywords(it.Title+" "+it.Excerpt, s.Keywords)
				}
			}
			if !matched {
				continue
			}
		}
		seen[key] = true
		it.ID = len(out) + 1
		out = append(out, it)
	}
	return out
}
func (a *App) TestSources(ctx context.Context) string {
	work, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	cfg := a.State.Snapshot().Config
	jobs := a.jobs(cfg)
	result := make([]string, len(jobs))
	for i := range result {
		result[i] = "超时"
	}
	parallel(work, len(jobs), func(i int) {
		_, e := a.fetchJob(work, cfg, jobs[i], true)
		if e == nil {
			result[i] = "正常"
		} else if work.Err() != nil {
			result[i] = "超时"
		} else {
			result[i] = "失败"
		}
	})
	lines := []string{}
	for i, s := range result {
		lines = append(lines, fmt.Sprintf("%s：%s", Clip(jobs[i].Name, 60), s))
	}
	if cfg.XEnabled {
		lines = append(lines, "X：暂未启用，后续版本开放直连")
	}
	return strings.Join(lines, "；")
}
