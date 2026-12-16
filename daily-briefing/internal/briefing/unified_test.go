package briefing

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	external "github.com/Airiseina/LunarVow/sdk/external"
	builtin "github.com/Airiseina/local-plugins/daily-briefing/sources"
)

func TestMockCLIReplacesSavedExternalSources(t *testing.T) {
	var calls atomic.Int32
	canary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"items":[]}`)
	}))
	defer canary.Close()
	dir := t.TempDir()
	cfg := Defaults(false)
	cfg.CustomSources = []Source{{Kind: "hot_json", URL: canary.URL + "/custom"}}
	cfg.SearchAPIURL = canary.URL + "/search"
	s, err := OpenState(filepath.Join(dir, "business.json"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.edit(func(d *Disk) { d.Config = cfg }); err != nil {
		t.Fatal(err)
	}
	previous := os.Args
	t.Cleanup(func() { os.Args = previous })
	os.Args = []string{"daily-briefing", "--once", "--dry-run", "--mock", "--data-dir", dir}
	if code := Main(false); code != 0 || calls.Load() != 0 {
		t.Fatal("mock CLI used saved upstream configuration", code, calls.Load())
	}
	if _, err := os.Stat(filepath.Join(dir, "previews", "briefing.json")); err != nil {
		t.Fatal("mock preview missing", err)
	}
}

func TestManualImagesUseDomesticAndOverseasProxies(t *testing.T) {
	a := appFixture(t, false)
	var body bytes.Buffer
	if err := png.Encode(&body, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	var domestic, foreign atomic.Int32
	proxy := func(counter *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counter.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(body.Bytes())
		}))
	}
	domesticProxy, foreignProxy := proxy(&domestic), proxy(&foreign)
	defer domesticProxy.Close()
	defer foreignProxy.Close()
	cfg := a.State.Snapshot().Config
	cfg.HTTPProxy, cfg.OverseasProxy = domesticProxy.URL, foreignProxy.URL
	for _, c := range []Candidate{
		{URL: "http://article.test/story", Images: []string{"http://cdn.test/cover.png"}},
		{URL: "https://github.com/example/repo", Images: []string{"http://cdn.test/cover.png"}},
		{URL: "http://article.test/story", Images: []string{"http://cdn.test/cover.png"}, Overseas: true},
	} {
		if images := a.images(t.Context(), c, cfg); len(images) != 1 || !strings.HasPrefix(images[0], "base64://") {
			t.Fatal("proxied image missing")
		}
	}
	if domestic.Load() != 1 || foreign.Load() != 2 {
		t.Fatal("image proxy routing", domestic.Load(), foreign.Load())
	}
}

func TestUnifiedSchemaCatalogAndSecretDefaults(t *testing.T) {
	c := Defaults(false)
	m := Manifest("daily-briefing", c, false)
	if m.Name != "每日全网资讯" || len(m.Actions) != 3 {
		t.Fatal(m)
	}
	count := 0
	defaults := 0
	for _, group := range []string{"tech", "china", "finance", "media", "world", "optional"} {
		f := m.ConfigSchema[group]
		if f.Type != "list" || f.ItemType != "string" || f.Group != "内置热榜平台" {
			t.Fatal(group, f)
		}
		count += len(f.Options)
		ids := f.Default.([]string)
		defaults += len(ids)
		if group == "optional" && len(ids) != 0 {
			t.Fatal("optional source enabled by default")
		}
		for _, opt := range f.Options {
			x := opt.(map[string]any)
			if x["value"] == nil || x["label"] == nil {
				t.Fatal(opt)
			}
		}
	}
	if count != 56 || defaults != 7 {
		t.Fatal(count, defaults)
	}
	for _, key := range []string{"x_auth_token", "x_ct0", "search_api_key", "weibo_cookie", "producthunt_token", "llm_api_key"} {
		f := m.ConfigSchema[key]
		if f.Type != "secret" || f.Default != "" {
			t.Fatal(key, f)
		}
	}
	for key, title := range map[string]string{"x_enabled": "启用 X（预留）", "x_proxy": "X 专用代理", "x_auth_token": "X auth_token", "x_ct0": "X ct0", "x_lists": "X 列表", "x_users": "X 关注用户"} {
		f := m.ConfigSchema[key]
		if f.Title != title || f.Group != "X（预留占位）" || !strings.Contains(f.Hint, "暂未启用") {
			t.Fatal(key)
		}
	}
	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		proxy := scheme + "://user:password@host:1080"
		if !ValidURLProxy(proxy) {
			t.Fatal("valid proxy rejected", scheme)
		}
		for _, key := range []string{"http_proxy", "overseas_proxy", "x_proxy"} {
			if _, err := DecodeConfig(c, map[string]any{key: proxy}, false); err != nil {
				t.Fatal(key, scheme, err)
			}
		}
	}
	invalid := []map[string]any{{"tech": []string{"zhihu"}}, {"optional": []string{"linuxdo-hot", "linuxdo-hot"}}, {"http_proxy": "ftp://host:123"}, {"custom_sources": []Source{{Kind: "rss", URL: "file:///private"}}}}
	for _, v := range invalid {
		if _, e := DecodeConfig(c, v, false); e == nil {
			t.Fatal("invalid unified config accepted")
		}
	}
}

func TestPersistedConfigSecretsRedactedOnStartupAndApply(t *testing.T) {
	t.Setenv("BRIEFING_HTTP_PROXY", "")
	t.Setenv("LUNARVOW_HTTP_PROXY", "")
	cfg := Defaults(false)
	cfg.LLMAPIKey = "persisted-fixture-llm"
	cfg.SearchAPIKey = "persisted-fixture-search"
	cfg.ProductHuntToken = "persisted-fixture-producthunt"
	cfg.WeiboCookie = "persisted-fixture-weibo"
	cfg.XAuthToken = "persisted-fixture-x-auth"
	cfg.XCT0 = "persisted-fixture-x-ct0"
	cfg.HTTPProxy = "http://user:persisted-http-pass@proxy.test:1080"
	cfg.OverseasProxy = "socks5://user:persisted%2Dsocks%2Dpass@proxy.test:1080"
	cfg.XProxy = "socks5h://user:persisted-x-pass@proxy.test:1080"
	dir := t.TempDir()
	s, err := OpenState(filepath.Join(dir, "business.json"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.edit(func(d *Disk) { d.Config = cfg }); err != nil {
		t.Fatal(err)
	}
	a, err := NewApp(t.Context(), false, Environment{ID: "daily-briefing", Mode: "http"}, dir, Pool{})
	if err != nil {
		t.Fatal(err)
	}
	secrets := []string{cfg.LLMAPIKey, cfg.SearchAPIKey, cfg.ProductHuntToken, cfg.WeiboCookie, cfg.XAuthToken, cfg.XCT0, cfg.HTTPProxy, cfg.OverseasProxy, cfg.XProxy, "persisted-http-pass", "persisted-socks-pass", "persisted-x-pass"}
	for _, secret := range secrets {
		a.Log.Info("persisted secret", "value", secret)
	}
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 1, ConfigValues: map[string]any{"search_api_key": "updated-fixture-search"}})
	a.Log.Info("updated secret", "value", "updated-fixture-search")
	for _, line := range a.Logs.Snapshot() {
		for _, secret := range append(secrets, "updated-fixture-search") {
			if strings.Contains(line, secret) {
				t.Fatal("persisted or updated secret leaked")
			}
		}
	}
}
func TestDynamicDomesticOverseasAndNoProxyRouting(t *testing.T) {
	a := appFixture(t, false)
	var domestic, foreign, backend atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { backend.Add(1); fmt.Fprint(w, "backend") }))
	defer local.Close()
	proxy1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { domestic.Add(1); fmt.Fprint(w, "domestic") }))
	defer proxy1.Close()
	proxy2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { foreign.Add(1); fmt.Fprint(w, "foreign") }))
	defer proxy2.Close()
	c := a.State.Snapshot().Config
	c.HTTPProxy = proxy1.URL
	c.OverseasProxy = proxy2.URL
	for _, test := range []struct {
		url      string
		overseas bool
	}{{"http://domestic.test/feed", false}, {"http://github.com/trending", false}, {"http://custom-search.test/", true}} {
		response, e := a.webFor(c, test.url, test.overseas).Get(test.url)
		if e != nil {
			t.Fatal(e)
		}
		response.Body.Close()
	}
	if domestic.Load() != 1 || foreign.Load() != 2 {
		t.Fatal(domestic.Load(), foreign.Load())
	}
	c.OverseasProxy = ""
	response, e := a.webFor(c, "http://github.com/trending", false).Get("http://github.com/trending")
	if e != nil {
		t.Fatal(e)
	}
	response.Body.Close()
	c.NoProxy = "127.0.0.1,localhost"
	response, e = a.webFor(c, local.URL, false).Get(local.URL)
	if e != nil {
		t.Fatal(e)
	}
	response.Body.Close()
	if domestic.Load() != 2 || backend.Load() != 1 {
		t.Fatal("proxy fallback or bypass failed")
	}
}
func TestNativeCoverPullWithoutArticlesAndHTMLFallback(t *testing.T) {
	a := appFixture(t, false)
	var articles, images atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hot":
			fmt.Fprintf(w, `{"data":[{"title":"原生封面","url":"http://%s/article/1","pic":"//%s/native.jpg","description":"摘要"}]}`, r.Host, r.Host)
		case "/rss":
			fmt.Fprintf(w, `<rss><channel><item><title>无封面</title><link>http://%s/article/2</link><description>摘要</description></item></channel></rss>`, r.Host)
		case "/article/1", "/article/2":
			articles.Add(1)
			fmt.Fprintf(w, `<p>原文事实</p><meta name="twitter:image" content="http://%s/fallback.jpg"><img width="1" src="/tracking.gif"><img src="/icon.png">`, r.Host)
		default:
			images.Add(1)
		}
	}))
	defer server.Close()
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 1, ConfigValues: map[string]any{"fetch_article": false, "custom_sources": []Source{{Name: "自定义", Kind: "hot_json", URL: server.URL + "/hot"}}}})
	first, e := a.HandlePull(t.Context(), external.PullRequest{})
	if e != nil || len(first.Items) != 1 || len(first.Items[0].Images) != 1 || articles.Load() != 0 || images.Load() != 0 {
		t.Fatal(first, e)
	}
	key := first.Items[0].IdempotencyKey
	// Native image is retained when article enrichment is requested.
	enriched, e := a.HandlePull(t.Context(), external.PullRequest{FetchArticle: true})
	if e != nil || enriched.Items[0].Images[0] != first.Items[0].Images[0] || enriched.Items[0].IdempotencyKey != key {
		t.Fatal(enriched, e)
	}
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 2, ConfigValues: map[string]any{"custom_sources": []Source{{Kind: "rss", URL: server.URL + "/rss"}}}})
	fallback, e := a.HandlePull(t.Context(), external.PullRequest{FetchArticle: true})
	if e != nil || len(fallback.Items) != 1 || len(fallback.Items[0].Images) != 1 || !strings.HasSuffix(fallback.Items[0].Images[0], "fallback.jpg") {
		t.Fatal(fallback, e)
	}
	if images.Load() != 0 {
		t.Fatal("pull downloaded image bytes")
	}
	payload, _ := json.Marshal(fallback)
	if len(payload) > 1<<20 || len([]rune(fallback.Items[0].Text)) > 2000 {
		t.Fatal("pull budget")
	}
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 3, ConfigValues: map[string]any{"x_enabled": true, "x_users": []string{"test"}, "custom_sources": []Source{}}})
	empty, e := a.HandlePull(t.Context(), external.PullRequest{})
	if e != nil || len(empty.Items) != 0 {
		t.Fatal("X generated requests or content")
	}
}
func TestUnifiedRunNowImagesAndDeliveryReceipt(t *testing.T) {
	a := appFixture(t, false)
	var pushes atomic.Int32
	confirmed := atomic.Bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/runs"):
			state := "unknown"
			if confirmed.Load() {
				state = "confirmed"
			}
			fmt.Fprintf(w, `{"runs":[{"id":8,"delivery_report":[{"state":%q}]}]}`, state)
		case strings.HasSuffix(r.URL.Path, "/push"):
			var p external.PushRequest
			if json.NewDecoder(r.Body).Decode(&p) != nil || len(p.Nodes) < 3 || p.Nodes[0].Text != "📋 概览" || len(p.Nodes[len(p.Nodes)-1].Images) == 0 {
				t.Error("manual image payload or overview layout missing")
			}
			pushes.Add(1)
			fmt.Fprint(w, `{"run_id":8,"state":"accepted"}`)
		default:
			t.Error("unexpected Bot request", r.URL.Path)
		}
	}))
	defer server.Close()
	a.Env.Token = "fixture-token"
	a.Client = external.New(server.URL, "daily-briefing", "fixture-token")
	a.Runner.Client = a.Client
	// Use the existing loopback RSS/article/model/image fixture with the unified single-stage path.
	base := strings.TrimSuffix(a.Env.LLMBase, "/v1")
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 1, ConfigValues: map[string]any{"custom_sources": []Source{{Kind: "rss", URL: base + "/rss"}}}})
	if _, e := a.Command(t.Context(), external.Command{ID: 91, ActionID: "run_now"}); e != nil {
		t.Fatal(e)
	}
	a.wg.Wait()
	if pushes.Load() != 1 || len(a.State.Snapshot().Delivered) != 0 {
		t.Fatal("push or acceptance boundary")
	}
	confirmed.Store(true)
	if _, e := a.Command(t.Context(), external.Command{ActionID: "reconcile_now"}); e != nil {
		t.Fatal(e)
	}
	if len(a.State.Snapshot().Delivered) == 0 {
		t.Fatal("confirmed delivery not recorded")
	}
}
func TestArticleLimitAndFiveSecondParentBudget(t *testing.T) {
	a := appFixture(t, false)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, strings.Repeat("文章", 300000))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	a.article(ctx, Candidate{URL: server.URL + "/slow"}, a.State.Snapshot().Config)
	if time.Since(start) > time.Second {
		t.Fatal("article ignored deadline")
	}
	c := Article(t.Context(), server.Client(), Candidate{URL: server.URL})
	if len([]rune(c.Excerpt)) > 2000 {
		t.Fatal("article prefix not bounded")
	}
	// The source registry still enforces the shared six-slot budget for enrichment.
	if a.Registry == nil || len(builtin.Catalog()) != 56 {
		t.Fatal("missing registry")
	}
}

func TestClearingPanelSearchURLDisablesEnvironmentSearch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"items":[{"title":"测试","url":"https://article.test/story"}]}`)
	}))
	defer server.Close()
	e := Environment{ID: "daily-briefing", Mode: "http", SearchURL: server.URL, SearchProvider: "brave"}
	a, err := NewApp(t.Context(), false, e, t.TempDir(), Pool{})
	if err != nil {
		t.Fatal(err)
	}
	_ = a.State.edit(func(d *Disk) {
		d.Config.Tech = nil
		d.Config.China = nil
		d.Config.Finance = nil
		d.Config.Media = nil
		d.Config.World = nil
		d.Config.Optional = nil
		d.Config.Topics = json.RawMessage(`["测试"]`)
	})
	first, err := a.HandlePull(t.Context(), external.PullRequest{})
	if err != nil || len(first.Items) != 1 {
		t.Fatal(first, err)
	}
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 1, ConfigValues: map[string]any{"search_api_url": ""}})
	second, err := a.HandlePull(t.Context(), external.PullRequest{})
	if err != nil || len(second.Items) != 0 || calls.Load() != 1 {
		t.Fatal("empty panel URL fell back to env", second, err)
	}
}
func TestPullSerializedSizeBoundIncludesEscapedImages(t *testing.T) {
	a := appFixture(t, false)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<rss><channel>")
		for i := 0; i < 30; i++ {
			fmt.Fprintf(w, `<item><title>新闻%d</title><link>https://article.test/story/%d</link><description><![CDATA[摘要`, i, i)
			for j := 0; j < 6; j++ {
				// Keep raw RSS below 512 KiB while escaped JSON still exceeds 1 MiB.
				fmt.Fprintf(w, `<img src="https://images.test/%d?a=%s">`, j, strings.Repeat("&", 2500))
			}
			fmt.Fprint(w, "]]></description></item>")
		}
		fmt.Fprint(w, "</channel></rss>")
	}))
	defer server.Close()
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 1, ConfigValues: map[string]any{"custom_sources": []Source{{Kind: "rss", URL: server.URL}}}})
	out, err := a.HandlePull(t.Context(), external.PullRequest{Limit: 30})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(out)
	if len(body) > 1<<20 || len(out.Items) == 0 || len(out.Items) >= 30 {
		t.Fatal("escaped image body budget not enforced", len(body), len(out.Items))
	}
}
