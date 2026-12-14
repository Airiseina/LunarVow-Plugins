package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Airiseina/LunarVow/sdk/external"
	"github.com/Airiseina/local-plugins/fish-chicken/engines"
)

func testApp(t *testing.T, handler http.HandlerFunc) *App {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	a, err := NewApp(t.TempDir(), external.NewRingLogHandler(nil))
	if err != nil {
		t.Fatal(err)
	}
	a.service.Endpoints = engines.Endpoints{SauceNAO: s.URL, TraceMoe: s.URL, IQDB: s.URL, SerpAPI: s.URL, SearchAPI: s.URL, Upload: s.URL}
	a.config.Apply(map[string]any{"engines": []string{"saucenao"}, "search_interval_sec": 0, "per_user_cooldown_sec": 0})
	return a
}
func imageRequest(user, image string) external.ChatToolRequest {
	return external.ChatToolRequest{UserKey: user, ImageBase64: base64.StdEncoding.EncodeToString([]byte(image))}
}
func quota(t *testing.T, a *App, want int) {
	t.Helper()
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	if a.store.state.Global != want {
		t.Fatalf("quota=%d want=%d", a.store.state.Global, want)
	}
}
func waitFor(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !predicate() {
		if time.Now().After(deadline) {
			t.Fatal("condition timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCacheHitSkipsQuotaCooldownAndBusyQueue(t *testing.T) {
	var calls atomic.Int32
	a := testApp(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"results":[{"header":{"similarity":"95"},"data":{"author_name":"Alice","ext_urls":["https://x.com/alice/status/1"]}}]}`)
	})
	a.config.Apply(map[string]any{"per_user_cooldown_sec": 600, "quota_per_user_day": 1, "quota_global_day": 1})
	first, err := a.Search(context.Background(), imageRequest("u", "same"))
	if err != nil || !first.QuoteOrigin {
		t.Fatal(first, err)
	}
	quota(t, a, 1)
	a.queue.mu.Lock()
	a.queue.active = true
	a.queue.waiting = []*ticket{{ready: make(chan struct{})}, {ready: make(chan struct{})}, {ready: make(chan struct{})}}
	a.queue.mu.Unlock()
	done := make(chan external.ChatToolResponse, 1)
	go func() { r, _ := a.Search(context.Background(), imageRequest("u", "same")); done <- r }()
	select {
	case r := <-done:
		if !strings.Contains(r.ReplyText, "命中缓存") {
			t.Fatal(r)
		}
	case <-time.After(time.Second):
		t.Fatal("cache queued")
	}
	quota(t, a, 1)
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}
func TestDegradedConsumesQuotaNeverCached(t *testing.T) {
	for _, kind := range []string{"429", "403", "timeout", "network"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			a := testApp(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				switch kind {
				case "429":
					w.WriteHeader(429)
				case "403":
					w.WriteHeader(403)
				case "timeout":
					_ = r.ParseMultipartForm(1 << 20)
					<-r.Context().Done()
				case "network":
					conn, _, err := w.(http.Hijacker).Hijack()
					if err == nil {
						conn.Close()
					}
				}
			})
			if kind == "timeout" {
				a.service.Timeout = 15 * time.Millisecond
			}
			for range 2 {
				r, err := a.Search(context.Background(), imageRequest("u", "same"))
				if err != nil || !strings.Contains(r.ReplyText, "提示") || strings.Contains(r.ReplyText, "命中缓存") {
					t.Fatal(r, err)
				}
			}
			quota(t, a, 2)
			if calls.Load() != 2 {
				t.Fatal(calls.Load())
			}
			if len(a.store.state.Cache) != 0 {
				t.Fatal("degraded cached")
			}
		})
	}
}

func TestMixedEngineFailurePreventsCaching(t *testing.T) {
	var calls atomic.Int32
	a := testApp(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/trace" {
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, `{"results":[]}`)
	})
	a.service.Endpoints.TraceMoe = a.service.Endpoints.SauceNAO + "/trace"
	a.config.Apply(map[string]any{"engines": []string{"saucenao", "tracemoe"}})
	for range 2 {
		response, err := a.Search(context.Background(), imageRequest("u", "same"))
		if err != nil || !strings.Contains(response.ReplyText, "tracemoe") || strings.Contains(response.ReplyText, "命中缓存") {
			t.Fatal(response, err)
		}
	}
	quota(t, a, 2)
	if calls.Load() != 4 || len(a.store.state.Cache) != 0 {
		t.Fatal("partial success cached", calls.Load())
	}
}

func TestMultiEngineSearchOnlySleepsBetweenUserSearches(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	starts := make(chan time.Time, 6)
	var sleeps []time.Duration
	a := testApp(t, func(w http.ResponseWriter, r *http.Request) {
		clockMu.Lock()
		starts <- now
		now = now.Add(time.Second)
		clockMu.Unlock()
		fmt.Fprint(w, `{"results":[],"result":[]}`)
	})
	a.queue.now = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return now }
	a.now = a.queue.now
	a.queue.sleep = func(ctx context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
		return ctx.Err()
	}
	a.config.Apply(map[string]any{"engines": []string{"iqdb", "saucenao", "tracemoe"}, "search_interval_sec": 3})
	for i, image := range []string{"one", "two"} {
		if _, err := a.Search(context.Background(), imageRequest("u", image)); err != nil {
			t.Fatal(err)
		}
		if len(sleeps) != i {
			t.Fatalf("search %d: got %v sleeps; expected no pauses between engines", i+1, sleeps)
		}
	}
	if sleeps[0] != 3*time.Second {
		t.Fatalf("inter-search sleep=%v", sleeps)
	}
	close(starts)
	var previous time.Time
	count := 0
	for start := range starts {
		expectedGap := time.Second
		if count == 3 {
			expectedGap += 3 * time.Second
		}
		if !previous.IsZero() && start.Sub(previous) != expectedGap {
			t.Fatalf("engine call %d: start spacing=%s, want=%s", count+1, start.Sub(previous), expectedGap)
		}
		previous = start
		count++
	}
	if count != 6 {
		t.Fatalf("engine calls=%d", count)
	}
	quota(t, a, 2)
}

func TestCacheByteBudget(t *testing.T) {
	c := NewConfigStore().Snapshot()
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := range 10 {
		if err = s.Put(fmt.Sprint(i), []engines.Candidate{{Title: strings.Repeat("x", 512<<10)}}, now.Add(time.Duration(i)*time.Second), c); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.state.Cache) > 3 {
		t.Fatal("byte budget not enforced", len(s.state.Cache))
	}
}
func TestQuotaBeijingBoundaryAndPersistence(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := NewConfigStore().Snapshot()
	c.UserQuota = 1
	c.GlobalQuota = 2
	before := time.Date(2026, 12, 14, 15, 59, 59, 0, time.UTC)
	if err = s.Consume("u", before, c); err != nil {
		t.Fatal(err)
	}
	if err = s.Consume("u", before, c); err == nil {
		t.Fatal("user quota missing")
	}
	if err = s.Consume("v", before, c); err != nil {
		t.Fatal(err)
	}
	if err = s.Consume("w", before, c); err == nil {
		t.Fatal("global quota missing")
	}
	if err = s.Consume("u", before.Add(time.Second), c); err != nil {
		t.Fatal(err)
	}
	if s.state.Day != "2026-12-15" || s.state.Global != 1 || len(s.state.Users) != 1 {
		t.Fatal(s.state)
	}
	loaded, err := NewStore(strings.TrimSuffix(s.file, string(os.PathSeparator)+"state.json"))
	if err != nil || loaded.state.Global != 1 {
		t.Fatal(err)
	}
	if loaded.Consume("u", before.Add(time.Second), c) == nil {
		t.Fatal("quota not persisted")
	}
}
func TestCacheKeyTTLAndOldestCap(t *testing.T) {
	c := NewConfigStore().Snapshot()
	c.CacheDays = 1
	c.CacheMax = 2
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	candidate := []engines.Candidate{{URL: "https://x.com/a"}}
	if cacheKey([]byte("x"), []string{"iqdb", "saucenao", "iqdb"}) != cacheKey([]byte("x"), []string{"saucenao", "iqdb"}) {
		t.Fatal("noncanonical key")
	}
	for i := range 3 {
		if err = s.Put(fmt.Sprint(i), candidate, now.Add(time.Duration(i)*time.Second), c); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := s.Get("0", now.Add(3*time.Second), c); ok {
		t.Fatal("oldest retained")
	}
	if _, ok := s.Get("2", now.Add(24*time.Hour+3*time.Second), c); ok {
		t.Fatal("expired retained")
	}
	raw, err := os.ReadFile(s.file)
	if err != nil || !json.Valid(raw) {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(strings.TrimSuffix(s.file, string(os.PathSeparator)+"state.json"))
	if len(entries) != 1 {
		t.Fatal("leftover temporary file")
	}
}
func TestFiveConcurrentRequestsSerializeWithFinishInterval(t *testing.T) {
	q := NewQueue()
	var clockMu sync.Mutex
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	q.now = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return now }
	q.sleep = func(ctx context.Context, d time.Duration) error {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
		return ctx.Err()
	}
	cfg := NewConfigStore().Snapshot()
	cfg.MaxQueue = 4
	cfg.Cooldown = 0
	cfg.SearchInterval = 3
	entered := make(chan struct{})
	release := make(chan struct{})
	errs := make(chan error, 5)
	var active atomic.Int32
	var starts []time.Time
	var startsMu sync.Mutex
	run := func(id int) {
		errs <- q.Do(context.Background(), fmt.Sprint(id), cfg, func() error {
			if active.Add(1) != 1 {
				t.Error("overlap")
			}
			defer active.Add(-1)
			startsMu.Lock()
			starts = append(starts, q.now())
			startsMu.Unlock()
			if id == 0 {
				close(entered)
				<-release
			}
			clockMu.Lock()
			now = now.Add(2 * time.Second)
			clockMu.Unlock()
			return nil
		})
	}
	go run(0)
	<-entered
	for i := 1; i < 5; i++ {
		go run(i)
	}
	waitFor(t, func() bool { q.mu.Lock(); defer q.mu.Unlock(); return len(q.waiting) == 4 })
	close(release)
	for range 5 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i < 5; i++ {
		if starts[i].Sub(starts[i-1]) != 5*time.Second {
			t.Fatalf("start spacing %v", starts)
		}
	}
}
func TestQueueOverflowCancellationAndCooldown(t *testing.T) {
	q := NewQueue()
	c := NewConfigStore().Snapshot()
	c.SearchInterval = 0
	c.MaxQueue = 1
	first := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 2)
	go func() {
		done <- q.Do(context.Background(), "first", c, func() error { close(first); <-release; return nil })
	}()
	<-first
	ctx, cancel := context.WithCancel(context.Background())
	go func() { done <- q.Do(ctx, "queued", c, func() error { t.Error("cancelled work ran"); return nil }) }()
	waitFor(t, func() bool { q.mu.Lock(); defer q.mu.Unlock(); return len(q.waiting) == 1 })
	if err := q.Do(context.Background(), "overflow", c, func() error { t.Error("overflow ran"); return nil }); err == nil || !strings.Contains(err.Error(), "队列") {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
	q.mu.Lock()
	waiting := len(q.waiting)
	q.mu.Unlock()
	if waiting != 0 {
		t.Fatal("cancelled slot retained")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := q.Do(context.Background(), "first", c, func() error { return nil }); err == nil || !strings.Contains(err.Error(), "太快") {
		t.Fatal(err)
	}
}
func TestAppOverflowDoesNotConsumeQuota(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	a := testApp(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		fmt.Fprint(w, `{"results":[]}`)
	})
	a.config.Apply(map[string]any{"max_queue": 1})
	done := make(chan struct{}, 2)
	go func() { a.Search(context.Background(), imageRequest("one", "one")); done <- struct{}{} }()
	<-entered
	go func() { a.Search(context.Background(), imageRequest("two", "two")); done <- struct{}{} }()
	waitFor(t, func() bool { a.queue.mu.Lock(); defer a.queue.mu.Unlock(); return len(a.queue.waiting) == 1 })
	r, _ := a.Search(context.Background(), imageRequest("three", "three"))
	if !strings.Contains(r.ReplyText, "队列已满") {
		t.Fatal(r)
	}
	quota(t, a, 1)
	close(release)
	<-done
	<-done
	quota(t, a, 2)
}
func TestConvergenceExactArtworkConsensusAndWeakFiltering(t *testing.T) {
	c := NewConfigStore().Snapshot()
	candidates := []engines.Candidate{
		{Engine: "lens_api", Name: "Visual", URL: "https://x.com/visual", Similarity: 1},
		{Engine: "lens_api", Name: "Exact", URL: "https://www.instagram.com/exact", Exact: true, Similarity: 1},
	}
	out := Converge(candidates, c)
	if len(out) != 1 || out[0].Handle != "exact" || out[0].Name != "Exact" || !out[0].Exact {
		t.Fatal(out)
	}
	candidates = []engines.Candidate{{Engine: "saucenao", Name: "Alice", URL: "https://twitter.com/alice/status/1", Similarity: 0.95}, {Engine: "lens_api", Name: "Alice", URL: "https://x.com/alice", Similarity: 1}, {Engine: "saucenao", Name: "Wrong Artist", URL: "https://www.pixiv.net/users/1", Similarity: 0.99}, {Engine: "iqdb", Name: "Wrong Artist", URL: "https://danbooru.donmai.us/posts/1", Similarity: 0.95}, {Engine: "tracemoe", Name: "Wrong Artist", URL: "https://anilist.co/anime/1", Similarity: 0.99, ExcludeFromConsensus: true}}
	out = Converge(candidates, c)
	if len(out) != 3 || out[0].Name != "Alice" || out[0].Platform != "Twitter/X" || out[0].Post == "" {
		t.Fatal(out)
	}
	onlyOne := Converge([]engines.Candidate{candidates[0], candidates[2], candidates[3]}, c)
	if onlyOne[0].Name != "Alice" {
		t.Fatal("artwork polluted consensus", onlyOne)
	}
	weak := []engines.Candidate{{Engine: "saucenao", URL: "https://www.pixiv.net/artworks/1", Similarity: 0.79}, {Engine: "iqdb", URL: "https://gelbooru.com/index.php?page=post&s=view&id=2", Similarity: 0.8}, {Engine: "tracemoe", URL: "https://anilist.co/anime/1", Similarity: 0.87, IsArtworkSite: true}}
	out = Converge(weak, c)
	if len(out) != 1 || out[0].Platform != "Gelbooru" || !strings.Contains(out[0].Post, "id=2") {
		t.Fatal(out)
	}
	c.DropWeakPixiv = false
	out = Converge(weak, c)
	if len(out) != 2 {
		t.Fatal(out)
	}
	c.TraceMin = 0.86
	out = Converge(weak, c)
	if len(out) != 3 {
		t.Fatal(out)
	}

	hit := func(engine, name, handle string) engines.Candidate {
		return engines.Candidate{Engine: engine, Name: name, URL: "https://x.com/" + handle, Similarity: 1}
	}
	for _, tc := range []struct {
		name       string
		candidates []engines.Candidate
		want       string
	}{
		{"single-engine unanimous", []engines.Candidate{hit("lens_api", "CoserA", "a1"), hit("lens_api", "CoserA", "a2")}, "CoserA"},
		{"single-engine majority", []engines.Candidate{hit("lens_api", "CoserA", "a1"), hit("lens_api", "Other", "b1"), hit("lens_api", "CoserA", "a2"), hit("lens_api", "CoserA", "a3")}, "CoserA"},
		{"single-engine conflicting single hits", []engines.Candidate{hit("lens_api", "CoserA", "a1"), hit("lens_api", "Other", "b1")}, ""},
		{"single-engine conflicting equal majorities", []engines.Candidate{hit("lens_api", "CoserA", "a1"), hit("lens_api", "Other", "b1"), hit("lens_api", "CoserA", "a2"), hit("lens_api", "Other", "b2")}, ""},
		{"engine corroboration beats hit count", []engines.Candidate{hit("saucenao", "CoserA", "a1"), hit("lens_api", "CoserA", "a2"), hit("lens_api", "Other", "b1"), hit("lens_api", "Other", "b2"), hit("lens_api", "Other", "b3")}, "CoserA"},
		{"engine tie broken by hits", []engines.Candidate{hit("saucenao", "CoserA", "a1"), hit("lens_api", "CoserA", "a2"), hit("lens_api", "CoserA", "a3"), hit("saucenao", "Other", "b1"), hit("lens_api", "Other", "b2")}, "CoserA"},
		{"conflicting engine and hit tie", []engines.Candidate{hit("saucenao", "CoserA", "a1"), hit("lens_api", "CoserA", "a2"), hit("saucenao", "Other", "b1"), hit("lens_api", "Other", "b2")}, ""},
		{"social URLs cannot multiply one hit", []engines.Candidate{{Engine: "lens_api", Name: "CoserA", URL: "https://x.com/a1", Related: []string{"https://instagram.com/a1", "https://weibo.com/u/123"}, Similarity: 1}, hit("lens_api", "Other", "b1")}, ""},
		{"excluded result cannot vote", []engines.Candidate{hit("lens_api", "CoserA", "a1"), {Engine: "saucenao", Name: "Other", URL: "https://x.com/b1", Similarity: 1, ExcludeFromConsensus: true}}, "CoserA"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewConfigStore().Snapshot()
			cfg.MaxAccounts = 10
			got := Converge(tc.candidates, cfg)
			if len(got) == 0 {
				t.Fatal("missing accounts")
			}
			for _, a := range got {
				if !a.Artwork && a.Name != tc.want {
					t.Fatalf("name=%q want=%q; accounts=%+v", a.Name, tc.want, got)
				}
			}
		})
	}
}

func TestArtworkPlatformLabelsAndSanitizedLinks(t *testing.T) {
	for _, tc := range []struct{ domain, label string }{
		{"danbooru.donmai.us", "Danbooru"}, {"gelbooru.com", "Gelbooru"}, {"yande.re", "Yandere"},
		{"konachan.com", "Konachan"}, {"konachan.net", "Konachan"}, {"zerochan.net", "Zerochan"},
		{"anilist.co", "AniList"}, {"trace.moe", "trace moe"},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			a, ok := normalizeAccount(engines.Candidate{}, "https://"+tc.domain+"/posts/1")
			if !ok || !a.Artwork || a.Platform != tc.label {
				t.Fatal(a, ok)
			}
			reply := Reply([]Account{a}, nil, 0, false).ReplyText
			if !strings.Contains(reply, "平台："+tc.label) || !strings.Contains(reply, "https冒号//"+strings.ReplaceAll(tc.domain, ".", "点")) {
				t.Fatal(reply)
			}
			for _, line := range strings.Split(reply, "\n") {
				if !strings.HasPrefix(line, "耗时") && (strings.Contains(line, ".") || strings.Contains(line, "https://")) {
					t.Fatal("unsanitized link", line)
				}
			}
		})
	}
}
func TestPlatformNormalizationAndURLFiltering(t *testing.T) {
	for _, tc := range []struct{ url, platform, handle string }{{"https://twitter.com/SomeOne/status/1?utm_source=x", "Twitter/X", "SomeOne"}, {"https://weibo.com/u/123", "微博", "123"}, {"https://space.bilibili.com/456", "哔哩哔哩", "456"}, {"https://instagram.com/coser/", "Instagram", "coser"}, {"https://pixiv.net/en/users/42", "Pixiv", "42"}} {
		a, ok := normalizeAccount(engines.Candidate{}, tc.url)
		if !ok || a.Platform != tc.platform || a.Handle != tc.handle {
			t.Fatal(a, ok)
		}
	}
	for _, u := range []string{"https://tracker.example/click", "https://cdn.example/a", "https://x.com/a.jpg", "https://user:password@x.com/a", "javascript:alert(1)", "https://evilx.com/coser"} {
		if _, ok := normalizeAccount(engines.Candidate{}, u); ok {
			t.Fatal(u)
		}
	}
}

func TestMultiPlatformCandidateNormalizationAndCap(t *testing.T) {
	c := NewConfigStore().Snapshot()
	c.MaxAccounts = 10
	out := Converge([]engines.Candidate{{Engine: "saucenao", Similarity: 0.95, AuthorURL: "https://www.pixiv.net/users/42", URL: "https://www.pixiv.net/artworks/5", Related: []string{"https://twitter.com/alice/status/123", "https://weibo.com/u/123", "https://space.bilibili.com/456", "https://instagram.com/alice/"}}}, c)
	if len(out) != 5 {
		t.Fatal("cross-platform account lost", out)
	}
	for _, a := range out {
		if a.Handle == "alice" && a.Platform == "Instagram" && a.Post != "" {
			t.Fatal("profile mislabeled as post", a)
		}
	}
	c.MaxAccounts = 2
	if got := Converge([]engines.Candidate{{Engine: "lens_api", Similarity: 1, URL: "https://x.com/a", Related: []string{"https://x.com/b", "https://x.com/c"}}}, c); len(got) != 2 {
		t.Fatal(got)
	}
	for _, raw := range []string{"https://m.weibo.cn/detail/123", "https://t.bilibili.com/123", "https://pixiv.net/member_illust.php?mode=medium&illust_id=42"} {
		a, ok := normalizeAccount(engines.Candidate{}, raw)
		if !ok || a.Post == "" {
			t.Fatal(raw, a)
		}
	}
	a, ok := normalizeAccount(engines.Candidate{}, "https://twitter.com/alice")
	if !ok || a.Post != "" || a.Profile != "https://x.com/alice" {
		t.Fatal(a)
	}
}
func TestReplySanitizationRelatedLimitAndFooter(t *testing.T) {
	a := Account{Platform: "Pixiv", Name: "name.with.dot", Post: "https://www.pixiv.net/artworks/42", Artwork: true, Related: []string{"https://example.com/a", "https://example.org/b", "https://example.net/c", "https://cdn.example/x.png"}}
	r := Reply([]Account{a, a}, nil, 1800*time.Millisecond, true)
	if !r.QuoteOrigin || strings.Contains(r.ReplyText, "http://") || strings.Contains(r.ReplyText, "https://") || strings.Count(r.ReplyText, "相关链接：") != 2 || !strings.Contains(r.ReplyText, "仅命中画作/图库站") || !strings.HasSuffix(r.ReplyText, "耗时 1.8s（命中缓存）") {
		t.Fatal(r)
	}
	for _, line := range strings.Split(r.ReplyText, "\n") {
		if !strings.HasPrefix(line, "耗时") && strings.Contains(line, ".") {
			t.Fatal("raw dot", line)
		}
	}
	if !strings.Contains(r.ReplyText, "https冒号//www点pixiv点net") {
		t.Fatal(r)
	}
	if !strings.HasSuffix(Reply(nil, nil, 0, false).ReplyText, "耗时 0.0s") {
		t.Fatal("footer")
	}
}
func TestConfigSnapshotAndSchema(t *testing.T) {
	s := NewConfigStore()
	c := s.Snapshot()
	if c.SearchInterval != 20 || c.CacheMax != 500 || c.TraceMin != 0.88 || !c.StrictConsensus {
		t.Fatal(c)
	}
	s.Apply(map[string]any{"max_queue": 99, "engines": []string{"iqdb", "iqdb", "invalid"}, "search_interval_sec": -1})
	c = s.Snapshot()
	if c.MaxQueue != 20 || c.SearchInterval != 0 || !reflect.DeepEqual(c.Engines, []string{"iqdb"}) {
		t.Fatal(c)
	}
	c.Engines[0] = "changed"
	if s.Snapshot().Engines[0] != "iqdb" {
		t.Fatal("mutable snapshot")
	}
	for key, f := range configSchema() {
		if f.Title == "" || f.Group == "" || f.Order == nil {
			t.Fatal(key)
		}
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			for range 50 {
				s.Apply(map[string]any{"cache_days": 30})
				_ = s.Snapshot()
			}
		})
	}
	wg.Wait()
}
func TestRunnerHTTPIntegrationConfigDoesNotBlockSearchAndSecretHygiene(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	a := testApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			w.WriteHeader(403)
			return
		}
		calls.Add(1)
		close(entered)
		<-release
		fmt.Fprint(w, `{"results":[]}`)
	})
	var logs bytes.Buffer
	a.log = external.NewRingLogHandler(slog.NewTextHandler(&logs, nil))
	r := a.Runner("bearer-test-secret")
	handler := r.Handler()
	request := func(method, path, body string) *httptest.ResponseRecorder {
		q := httptest.NewRequest(method, path, strings.NewReader(body))
		q.Header.Set("Authorization", "Bearer bearer-test-secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, q)
		return w
	}
	w := request("GET", "/manifest", "")
	var manifest external.Manifest
	if json.Unmarshal(w.Body.Bytes(), &manifest) != nil || manifest.PluginID != "fish-chicken" || len(manifest.ChatTriggers) != 1 || manifest.Capabilities[0] != "chat_tool" {
		t.Fatal(w.Body.String())
	}
	w = request("PUT", "/config", `{"enabled":true,"config_version":1,"config_values":{"engines":["saucenao"],"search_interval_sec":0,"per_user_cooldown_sec":0,"saucenao_api_key":"initial-sauce-key","lens_api_key":"initial-lens-key"}}`)
	if w.Code != 200 {
		t.Fatal(w)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- request("POST", "/chat-tools/find_chicken", `{"user_key":"u","image_base64":"aW1hZ2U="}`)
	}()
	<-entered
	updated := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		updated <- request("PUT", "/config", `{"enabled":true,"config_version":2,"config_values":{"saucenao_api_key":"rotated-sauce-key","lens_api_key":"rotated-lens-key","proxy_url":"http://proxy-user:proxy-password@127.0.0.1:1"}}`)
	}()
	select {
	case w = <-updated:
		if w.Code != 200 {
			t.Fatal(w)
		}
	case <-time.After(time.Second):
		t.Fatal("config blocked during search")
	}
	secretLog := "initial-sauce-key initial-lens-key rotated-sauce-key rotated-lens-key proxy-password Bearer bearer-test-secret"
	slog.New(a.log).Info(secretLog)
	allLogs := logs.String() + strings.Join(a.log.Snapshot(), "\n")
	for _, secret := range strings.Fields(secretLog) {
		if secret != "Bearer" && strings.Contains(allLogs, secret) {
			t.Fatal("log secret leak", secret)
		}
	}
	// Both hooks must register newly synced keys and proxy credentials.
	r.OnSync(context.Background(), external.Sync{ConfigValues: map[string]any{"saucenao_api_key": "sync-sauce-key", "proxy_url": ""}})
	slog.New(a.log).Info("sync-sauce-key")
	if strings.Contains(logs.String(), "sync-sauce-key") {
		t.Fatal("OnSync leaked")
	}
	close(release)
	w = <-done
	var response external.ChatToolResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || !response.QuoteOrigin {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("POST", "/actions/test_engines", `{"command_id":1}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "HTTP 403") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, secret := range []string{"initial-sauce-key", "rotated-lens-key", "proxy-password", "sync-sauce-key"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatal("action secret leak")
		}
	}
	if w = request("POST", "/chat-tools/unknown", `{}`); w.Code != 404 {
		t.Fatal(w)
	}
	w = request("PUT", "/config", `{"enabled":false,"config_version":3}`)
	if w.Code != 200 {
		t.Fatal(w)
	}
	if w = request("POST", "/chat-tools/find_chicken", `{}`); w.Code != 409 {
		t.Fatal(w)
	}
	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest("GET", "/manifest", nil))
	if unauth.Code != 401 {
		t.Fatal(unauth)
	}
}
