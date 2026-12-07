package briefing

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	external "github.com/Airiseina/LunarVow/sdk/external"
	"strings"
	"time"
)

// HandlePull snapshots configuration and only collects public material; no model or Bot API calls.
func (a *App) HandlePull(ctx context.Context, req external.PullRequest) (external.PullResponse, error) {
	snapshot := a.State.Snapshot()
	if !snapshot.Enabled {
		return external.PullResponse{}, errors.New("插件已停用")
	}
	fetchArticle := req.FetchArticle || snapshot.Config.FetchArticle
	work, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	limit := req.Limit
	if limit <= 0 {
		limit = 8
	}
	limit = min(limit, 20)
	collectCtx := work
	stop := func() {}
	if fetchArticle {
		collectCtx, stop = context.WithTimeout(work, 7*time.Second)
	}
	candidates := a.collectCandidates(collectCtx, snapshot.Config, false)
	stop()
	preferred := []Candidate{}
	fallback := []Candidate{}
	seen := map[string]bool{}
	for _, it := range candidates {
		if len(it.URL) > 4096 {
			continue
		}
		url := CanonicalURL(it.URL)
		if seen[url] {
			continue
		}
		text := it.Section + " " + it.Topic + " " + it.Title + " " + it.Excerpt
		if req.Topic != "" && !strings.Contains(strings.ToLower(text), strings.ToLower(req.Topic)) {
			continue
		}
		seen[url] = true
		it.URL = url
		matched := false
		for _, keyword := range req.Keywords {
			if keyword != "" && strings.Contains(strings.ToLower(text), strings.ToLower(keyword)) {
				matched = true
				break
			}
		}
		if matched {
			preferred = append(preferred, it)
		} else {
			fallback = append(fallback, it)
		}
	}
	selected := append(preferred, fallback...)
	selected = selected[:min(limit, len(selected))]
	if fetchArticle {
		parallel(work, len(selected), func(i int) { selected[i] = a.article(work, selected[i], snapshot.Config) })
	}
	out := external.PullResponse{Items: []external.PullItem{}}
	for _, it := range selected {
		images := []string{}
		for _, img := range it.Images {
			if ValidURL(img) && len(img) <= 4096 {
				images = append(images, img)
				if len(images) == 6 {
					break
				}
			}
		}
		var published *time.Time
		if !it.Published.IsZero() {
			t := it.Published
			published = &t
		}
		out.Items = append(out.Items, external.PullItem{IdempotencyKey: fmt.Sprintf("%s:%x", a.Env.ID, sha256.Sum256([]byte(it.URL))), Kind: "article", Title: Clip(it.Title, 300), URL: it.URL, Source: Clip(it.Source, 80), Section: Clip(it.Section, 80), Text: Clip(it.Excerpt, 2000), Images: images, PublishedAt: published})
		if b, e := json.Marshal(out); e != nil || len(b) > (1<<20)-256 {
			out.Items = out.Items[:len(out.Items)-1]
			break
		}
	}
	out.Summary = fmt.Sprintf("已采集 %d 条公开资讯", len(out.Items))
	return out, nil
}
