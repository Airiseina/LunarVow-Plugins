package briefing

import (
	"context"
	"encoding/json"
	"fmt"
	external "github.com/Airiseina/LunarVow/sdk/external"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPassiveHTTPBothPluginsWithoutKeysOrOutboundLoops(t *testing.T) {
	for _, hot := range []bool{false, true} {
		for _, token := range []string{"", "fixture-token"} {
			a := appFixture(t, hot)
			var calls atomic.Int32
			bot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); fmt.Fprint(w, `{"runs":[]}`) }))
			defer bot.Close()
			a.Env.Mode = "http"
			a.Env.Token = token
			a.Env.LLMBase = ""
			a.Env.LLMKey = ""
			a.Env.Model = ""
			a.Env.Bearer = ""
			a.Env.Host = "127.0.0.1"
			a.Client = external.New(bot.URL, a.Env.ID, token)
			a.Runner.Client = a.Client
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			a.Env.Port = strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
			listener.Close()
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- a.Serve(ctx) }()
			client := &http.Client{Timeout: time.Second}
			base := "http://127.0.0.1:" + a.Env.Port
			ready := false
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
				res, e := client.Get(base + "/manifest")
				if e == nil {
					res.Body.Close()
					ready = res.StatusCode == 200
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if !ready {
				cancel()
				<-done
				t.Fatal("HTTP did not start", hot)
			}
			if !hot {
				_ = a.State.edit(func(d *Disk) {
					d.Config.Sources = []Source{{Kind: "rss", URL: a.Env.MockSourceURL[:strings.LastIndex(a.Env.MockSourceURL, "/")] + "/rss"}}
				})
			}
			res, err := client.Post(base+"/pull", "application/json", strings.NewReader(`{}`))
			if err != nil {
				cancel()
				<-done
				t.Fatal(err)
			}
			var out external.PullResponse
			err = json.NewDecoder(res.Body).Decode(&out)
			res.Body.Close()
			if err != nil || res.StatusCode != 200 || len(out.Items) == 0 {
				cancel()
				<-done
				t.Fatal("keyless /pull", hot, out, err)
			}
			check, e := client.Post(base+"/actions/test_sources", "application/json", strings.NewReader(`{"command_id":1}`))
			if e != nil {
				cancel()
				<-done
				t.Fatal(e)
			}
			var receipt struct {
				State string `json:"state"`
			}
			e = json.NewDecoder(check.Body).Decode(&receipt)
			check.Body.Close()
			if e != nil || check.StatusCode != 200 || receipt.State != "completed" {
				cancel()
				<-done
				t.Fatal("keyless test_sources", hot, receipt, e)
			}
			time.Sleep(40 * time.Millisecond)
			cancel()
			if err = <-done; err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 0 {
				t.Fatal("HTTP mode started registration/heartbeat/timer/push", hot, token != "", calls.Load())
			}
		}
	}
	t.Setenv("PLUGIN_SERVER_PORT", "")
	if LoadEnvironment(true).Port != "8091" || LoadEnvironment(false).Port != "8090" {
		t.Fatal("default ports")
	}
}
func TestPullFilteringLimitCanonicalDedupAndOptionalArticle(t *testing.T) {
	a := appFixture(t, false)
	var models, images, articles atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/rss":
			fmt.Fprint(w, "<rss><channel>")
			for i := 0; i < 30; i++ {
				fmt.Fprintf(w, `<item><title>AI 开源工具 %d</title><link>http://%s/article/%d?utm_source=test</link><pubDate>%s</pubDate><description>公开摘录</description></item>`, i, r.Host, i, time.Now().Format(time.RFC1123Z))
			}
			fmt.Fprint(w, "</channel></rss>")
		case strings.HasPrefix(r.URL.Path, "/article/"):
			articles.Add(1)
			fmt.Fprintf(w, `<p>公开事实正文</p><img src="http://%s/image">`, r.Host)
		case r.URL.Path == "/image":
			images.Add(1)
		default:
			models.Add(1)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	a.Env.LLMBase = server.URL
	_ = a.State.edit(func(d *Disk) {
		d.Config.Sources = []Source{{Kind: "rss", URL: server.URL + "/rss"}}
		d.Config.FetchArticle = false
	})
	req := external.PullRequest{Topic: "AI", Keywords: []string{"+开源", "!广告"}, Limit: 100}
	out, err := a.HandlePull(t.Context(), req)
	if err != nil || len(out.Items) != 30 {
		t.Fatal(len(out.Items), err)
	}
	if articles.Load() != 0 || models.Load() != 0 || images.Load() != 0 {
		t.Fatal("unexpected enrichment")
	}
	for _, it := range out.Items {
		if strings.Contains(it.URL, "utm_") || it.IdempotencyKey == "" {
			t.Fatal("canonical identity")
		}
	}
	req.Limit = 1
	req.FetchArticle = true
	second, err := a.HandlePull(t.Context(), req)
	if err != nil || len(second.Items) != 1 || second.Items[0].Text != "公开事实正文" || second.Items[0].IdempotencyKey != out.Items[0].IdempotencyKey || articles.Load() != 1 || images.Load() != 0 || models.Load() != 0 {
		t.Fatal(second, err)
	}
	req.FetchArticle = false
	req.Limit = 0
	out, err = a.HandlePull(t.Context(), req)
	if err != nil || len(out.Items) != 8 {
		t.Fatal("default limit", len(out.Items), err)
	}
	req.Topic = "不存在"
	out, err = a.HandlePull(t.Context(), req)
	if err != nil || len(out.Items) != 0 {
		t.Fatal("topic filter")
	}
}
func TestPullHonorsRequestBudgetAndDoesNotNeedLLM(t *testing.T) {
	a := appFixture(t, false)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	_ = a.State.edit(func(d *Disk) {
		d.Config.Sources = []Source{{Kind: "rss", URL: server.URL}}
		d.Config.FetchArticle = false
	})
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _ = a.HandlePull(ctx, external.PullRequest{FetchArticle: true})
	if time.Since(start) > time.Second {
		t.Fatal("collection exceeded parent budget")
	}
}

func TestPullKeywordsPrioritizeLiteralMatchesAndFillFromTopicPool(t *testing.T) {
	a := appFixture(t, false)
	titles := []string{
		"AI 今日热点", "Gaming 通用资讯", "AI 深度学习进展", "AI +SDK 更新",
		"AI !Alert 公告", "AI 神经科学研究", "Gaming +SDK 新闻", "AI 广告说明", "AI SDK 和 Alert 普通术语",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<rss><channel>")
		for i, title := range titles {
			fmt.Fprintf(w, `<item><title>%s</title><link>http://example.test/news/%d</link><pubDate>%s</pubDate></item>`, title, i, time.Now().Format(time.RFC1123Z))
		}
		fmt.Fprint(w, "</channel></rss>")
	}))
	defer server.Close()
	if err := a.State.edit(func(d *Disk) {
		d.Config.Sources = []Source{{Kind: "rss", URL: server.URL}}
		d.Config.FetchArticle = false
	}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, topic string
		keywords    []string
		limit       int
		indices     []int
	}{
		{"partial_hits_stable_and_filled", "", []string{"神经科学", "深度学习"}, 4, []int{2, 5, 0, 1}},
		{"zero_hits_still_returns_general_news", "", []string{"人设兴趣词完全未命中"}, 3, []int{0, 1, 2}},
		{"plus_is_literal", "", []string{"+SDK"}, 3, []int{3, 6, 0}},
		{"exclamation_is_literal", "", []string{"!Alert"}, 3, []int{4, 0, 1}},
		{"both_prefixes_are_literal", "", []string{"+SDK", "!Alert"}, 4, []int{3, 4, 6, 0}},
		{"case_insensitive_substrings", "", []string{"sDk"}, 4, []int{3, 6, 8, 0}},
		{"topic_limits_fallback_pool", "ai", []string{"神经科学"}, 3, []int{5, 0, 2}},
		{"topic_excludes_other_topic_keyword_hits", "AI", []string{"+SDK"}, 3, []int{3, 0, 2}},
		{"topic_with_zero_keyword_hits", "AI", []string{"人设兴趣词完全未命中"}, 3, []int{0, 2, 3}},
		{"topic_with_no_candidates_stays_empty", "不存主题", []string{"SDK"}, 3, nil},
		{"no_keywords_preserves_source_order", "AI", nil, 3, []int{0, 2, 3}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := a.HandlePull(t.Context(), external.PullRequest{Topic: tc.topic, Keywords: tc.keywords, Limit: tc.limit})
			if err != nil {
				t.Fatal(err)
			}
			got := []string{}
			for _, it := range out.Items {
				got = append(got, it.Title)
			}
			want := []string{}
			for _, i := range tc.indices {
				want = append(want, titles[i])
			}
			if !slices.Equal(got, want) {
				t.Fatalf("wrong keyword priority/topic fallback: got %v want %v", got, want)
			}
		})
	}
}

func TestPullConfigFetchArticleEnrichesWithoutRequestFlag(t *testing.T) {
	a := appFixture(t, false)
	var articles atomic.Int32
	body := strings.Repeat("原文事实正文", 500)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rss":
			fmt.Fprintf(w, `<rss><channel><item><title>正文测试</title><link>http://%s/article</link><description>短摘要</description></item></channel></rss>`, r.Host)
		case "/article":
			articles.Add(1)
			fmt.Fprintf(w, `<nav>导航噪声</nav><article>%s<img src="/photo.jpg"></article>`, body)
		default:
			t.Error("unexpected model/image request", r.URL.Path)
		}
	}))
	defer server.Close()
	if err := a.State.edit(func(d *Disk) {
		d.Config.FetchArticle = true
		d.Config.Sources = []Source{{Kind: "rss", URL: server.URL + "/rss"}}
	}); err != nil {
		t.Fatal(err)
	}
	out, err := a.HandlePull(t.Context(), external.PullRequest{Limit: 1})
	if err != nil || len(out.Items) != 1 || articles.Load() != 1 {
		t.Fatal(out, err, articles.Load())
	}
	item := out.Items[0]
	if item.Text != string([]rune(body)[:2000]) || len(item.Images) != 1 || item.Images[0] != server.URL+"/photo.jpg" {
		t.Fatal(item)
	}
}

func TestPullPanelTopicsMergeAndHotUpdate(t *testing.T) {
	a := appFixture(t, false)
	var fetches atomic.Int32
	titles := []string{"普通消息", "GAME 新作", "AI 新模型", "其他资讯"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		fmt.Fprint(w, "<rss><channel>")
		for i, title := range titles {
			fmt.Fprintf(w, `<item><title>%s</title><link>https://article.test/%d</link></item>`, title, i)
		}
		fmt.Fprint(w, "</channel></rss>")
	}))
	defer server.Close()
	if err := a.State.edit(func(d *Disk) {
		d.Config.Sources = []Source{{Name: "测试平台", Kind: "rss", URL: server.URL}}
		d.Config.FetchArticle = false
		d.Config.Topics = json.RawMessage(`[" game ","GAME","","game"]`)
	}); err != nil {
		t.Fatal(err)
	}
	keywords := []string{" aI ", "AI", ""}
	out, err := a.HandlePull(t.Context(), external.PullRequest{Limit: 3, Keywords: keywords})
	if err != nil || len(out.Items) != 3 || out.Items[0].Title != titles[1] || out.Items[1].Title != titles[2] || out.Items[2].Title != titles[0] {
		t.Fatal("request keywords and panel topics were not merged", out, err)
	}
	if !slices.Equal(keywords, []string{" aI ", "AI", ""}) {
		t.Fatal("request keywords were mutated")
	}
	out, err = a.HandlePull(t.Context(), external.PullRequest{Limit: 1})
	if err != nil || len(out.Items) != 1 || out.Items[0].Title != titles[1] {
		t.Fatal("panel topics ignored without request keywords", out, err)
	}
	out, err = a.HandlePull(t.Context(), external.PullRequest{Limit: 1, Keywords: []string{}})
	if err != nil || len(out.Items) != 1 || out.Items[0].Title != titles[0] {
		t.Fatal("explicit empty keywords should select general material", out, err)
	}
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 1, ConfigValues: map[string]any{"topics": []string{"AI"}}})
	out, err = a.HandlePull(t.Context(), external.PullRequest{Limit: 1})
	if err != nil || len(out.Items) != 1 || out.Items[0].Title != titles[2] || fetches.Load() != 1 {
		t.Fatal("topic hot update did not rerank cached candidates", out, err, fetches.Load())
	}
}

func TestPullBalancesPlatformsAndEnrichesOnlyFirst16(t *testing.T) {
	for _, limit := range []int{24, 30} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			a := appFixture(t, false)
			var articleHits sync.Map
			var articleCount atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/feed/broken":
					w.WriteHeader(http.StatusServiceUnavailable)
				case strings.HasPrefix(r.URL.Path, "/feed/"):
					platform := strings.TrimPrefix(r.URL.Path, "/feed/")
					if platform == "disabled" {
						t.Error("disabled platform was fetched")
					}
					items := []map[string]string{}
					for i := 0; i < 30; i++ {
						title := fmt.Sprintf("新闻 %s/%d", platform, i)
						if platform == "a" {
							title = "AI " + title
						}
						items = append(items, map[string]string{"title": title, "url": fmt.Sprintf("http://%s/article/%s/%d", r.Host, platform, i), "description": "原生榜单摘要", "pic": fmt.Sprintf("http://%s/native/%s/%d.jpg", r.Host, platform, i)})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"data": items})
				case strings.HasPrefix(r.URL.Path, "/article/"):
					articleCount.Add(1)
					articleHits.Store(r.URL.Path, true)
					fmt.Fprint(w, `<article>详情正文</article><meta property="og:image" content="/fallback.jpg">`)
				default:
					t.Error("unexpected image or model request", r.URL.Path)
				}
			}))
			defer server.Close()
			disabled := false
			if err := a.State.edit(func(d *Disk) {
				d.Config.Topics = json.RawMessage(`["AI"]`)
				d.Config.FetchArticle = limit == 30
				d.Config.Sources = nil
				for _, name := range []string{"a", "b", "c", "broken"} {
					d.Config.Sources = append(d.Config.Sources, Source{Name: name, Kind: "hot_json", URL: server.URL + "/feed/" + name})
				}
				d.Config.Sources = append(d.Config.Sources, Source{Name: "disabled", Kind: "hot_json", URL: server.URL + "/feed/disabled", Enabled: &disabled})
			}); err != nil {
				t.Fatal(err)
			}
			out, err := a.HandlePull(t.Context(), external.PullRequest{Limit: limit, FetchArticle: limit == 24})
			if err != nil || len(out.Items) != limit || articleCount.Load() != 16 {
				t.Fatal("candidate or enrichment limit", len(out.Items), articleCount.Load(), err)
			}
			for i, item := range out.Items {
				if item.Source != []string{"a", "b", "c"}[i%3] {
					t.Fatal("one platform crowded out other healthy sources", i, item.Source)
				}
				_, fetched := articleHits.Load(strings.TrimPrefix(item.URL, server.URL))
				if fetched != (i < 16) || (i < 16 && item.Text != "详情正文") || (i >= 16 && item.Text != "原生榜单摘要") {
					t.Fatal("incorrect enrichment selection", i, item)
				}
				if len(item.Images) != 1 || !strings.Contains(item.Images[0], "/native/") {
					t.Fatal("native cover lost", i, item.Images)
				}
			}
		})
	}
}

func TestHTTPPassiveManifestKeepsCollectionAndLegacyModes(t *testing.T) {
	for _, hot := range []bool{false, true} {
		for _, env := range []Environment{{ID: "daily-briefing", Mode: "http"}, {ID: "daily-briefing", Mode: "pull"}, {ID: "daily-briefing", Mode: "http", AutoSchedule: true}} {
			a, err := NewApp(t.Context(), hot, env, t.TempDir(), Pool{})
			if err != nil {
				t.Fatal(err)
			}
			m := a.Runner.Manifest
			for i, key := range []string{"topics", "max_items", "fetch_article"} {
				field := m.ConfigSchema[key]
				if field.Group != "" || field.Order == nil || *field.Order != i+1 {
					t.Fatal("basic panel order", key, field)
				}
			}
			for i, key := range []string{"tech", "china", "finance", "media", "world", "optional"} {
				field := m.ConfigSchema[key]
				if field.Group != "内置热榜平台" || field.Order == nil || *field.Order != 10+i {
					t.Fatal("platform panel order", key, field)
				}
			}
			for key, field := range m.ConfigSchema {
				if field.Group == "" && !slices.Contains([]string{"topics", "max_items", "fetch_article"}, key) {
					t.Fatal("unexpected ungrouped panel field", key)
				}
			}
			for group, keys := range map[string][]string{"RSS 与自定义信源": {"enable_official_ai_rss", "custom_sources"}, "平台凭据（可选）": {"producthunt_token", "weibo_cookie"}} {
				for _, key := range keys {
					if m.ConfigSchema[key].Group != group {
						t.Fatal("panel group", key, group)
					}
				}
			}
			passive := env.Mode == "http" && !env.AutoSchedule
			for _, key := range []string{"llm_model", "llm_api_key", "schedule_times", "enable_images", "max_images"} {
				_, exists := m.ConfigSchema[key]
				if exists == passive {
					t.Fatal("mode field mismatch", env.Mode, env.AutoSchedule, key)
				}
			}
			for _, key := range []string{"tech", "china", "finance", "media", "world", "optional", "topics", "max_items", "fetch_article", "enable_official_ai_rss", "custom_sources", "http_proxy", "overseas_proxy", "no_proxy", "search_provider", "search_api_url", "search_api_key", "producthunt_token", "weibo_cookie", "x_enabled", "x_proxy", "x_auth_token", "x_ct0", "x_lists", "x_users"} {
				if _, exists := m.ConfigSchema[key]; !exists {
					t.Fatal("collection field missing", key)
				}
			}
			if passive {
				if !slices.Equal(m.Capabilities, []string{external.CapPullRead}) || len(m.Actions) != 1 || m.Actions[0].ID != "test_sources" {
					t.Fatal(m.Capabilities, m.Actions)
				}
			} else if len(m.Actions) != 3 || !slices.Contains(m.Capabilities, external.CapPushForward) {
				t.Fatal("legacy manifest changed", m)
			}
		}
	}
}
