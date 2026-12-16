package briefing

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	external "github.com/Airiseina/LunarVow/sdk/external"
)

func appFixture(t *testing.T, hot bool) *App {
	t.Helper()
	for _, k := range []string{"BRIEFING_HTTP_PROXY", "LUNARVOW_HTTP_PROXY", "RSSHUB_PROXY_URI", "TWITTER_AUTH_TOKEN", "BRIEFING_SCHEDULE"} {
		t.Setenv(k, "")
	}
	e, p, close := MockEnvironment()
	t.Cleanup(close)
	a, err := NewApp(t.Context(), hot, e, t.TempDir(), p)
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
	})
	return a
}
func TestFeedsHotAndEntityLimits(t *testing.T) {
	for _, raw := range []string{`<rss><channel><item><title>A</title><link>http://example.test/a</link></item></channel></rss>`, `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>A</title><link rel="alternate" href="http://example.test/a"/><updated>2026-12-06T01:00:00Z</updated></entry></feed>`} {
		items, e := ParseFeed([]byte(raw), Source{Name: "test"})
		if e != nil || len(items) != 1 || items[0].URL != "http://example.test/a" {
			t.Fatal(items, e)
		}
	}
	if _, e := ParseFeed([]byte(`<!DOCTYPE rss [<!ENTITY x SYSTEM "file:///private">]><rss><channel><item><title>&x;</title></item></channel></rss>`), Source{}); e == nil {
		t.Fatal("entity accepted")
	}
	for _, raw := range []string{`{"data":{"items":[{"title":"A","mobileUrl":"http://example.test/a"}]}}`, `{"web":{"results":[{"title":"A","link":"http://example.test/a"}]}}`} {
		items, e := ParseHot([]byte(raw), Source{})
		if e != nil || len(items) != 1 {
			t.Fatal(items, e)
		}
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(bytes.Repeat([]byte("x"), 600<<10)) }))
	defer s.Close()
	if _, e := FetchSource(t.Context(), s.Client(), Source{URL: s.URL, Kind: "rss"}); e == nil {
		t.Fatal("unbounded feed")
	}
	c := Article(t.Context(), s.Client(), Candidate{URL: s.URL})
	if len([]rune(c.Excerpt)) > 2000 {
		t.Fatal("unbounded article")
	}
	text, imgs := HTMLText([]byte(`<script>secret</script><style>bad</style><p>中文事实</p><img src="/ok.png">`), "http://example.test/a")
	if strings.Contains(text, "secret") || strings.Contains(text, "bad") || len(imgs) != 1 {
		t.Fatal(text, imgs)
	}
}
func TestConfigRetainsSnapshotAndEnabled(t *testing.T) {
	a := appFixture(t, true)
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 1, ConfigValues: map[string]any{"schedule_times": []string{"09:12"}}})
	for i, v := range []map[string]any{{"schedule_times": []string{"25:00"}}, {"max_images": 999}, {"topics": []string{"wrong"}}, nil} {
		a.Apply(external.Sync{Enabled: false, ConfigVersion: int64(i + 2), ConfigValues: v})
		d := a.State.Snapshot()
		if d.Enabled || d.Config.ScheduleTimes[0] != "09:12" {
			t.Fatal(d.Enabled, d.Config.ScheduleTimes)
		}
	}
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 0, ConfigValues: map[string]any{"schedule_times": []string{"10:10"}}})
	if a.State.Snapshot().Enabled {
		t.Fatal("stale config rolled back")
	}
	s, e := OpenState(a.State.path, Defaults(true))
	if e != nil || s.Snapshot().Config.ScheduleTimes[0] != "09:12" {
		t.Fatal(e)
	}
	if MatchKeywords("AI 广告", []string{"模型,开源,+AI,!广告"}) || !MatchKeywords("AI 模型更新", []string{"模型，开源,+AI,!广告"}) {
		t.Fatal("keyword rules")
	}
	now := time.Date(2026, 12, 6, 8, 30, 0, 0, Beijing)
	if got := NextTime(now, []string{"08:30", "21:15"}); got.Hour() != 21 || got.Day() != 6 {
		t.Fatal(got)
	}
}
func TestDeliveryReconciliationAndXQuota(t *testing.T) {
	a := appFixture(t, true)
	now := time.Now()
	c := Candidate{Title: "ＡＩ  更新", URL: "https://example.test/a?utm_source=x&ref=foo&keep=1"}
	fps := Fingerprints(c)
	if NormalTitle(c.Title) != "ai 更新" || CanonicalURL(c.URL) != "https://example.test/a?keep=1" {
		t.Fatal("canonicalization")
	}
	for _, state := range []string{"partial", "failed", "unknown"} {
		if e := a.State.Track(1, fps, now); e != nil {
			t.Fatal(e)
		}
		if e := a.State.Reconcile([]external.Run{{ID: 1, Report: []external.Delivery{{State: state}}}}, now); e != nil {
			t.Fatal(e)
		}
		if Delivered(c, a.State.Snapshot(), now) {
			t.Fatal(state)
		}
	}
	_ = a.State.Reconcile([]external.Run{{ID: 1, Report: []external.Delivery{{State: "confirmed"}}}}, now)
	if !Delivered(c, a.State.Snapshot(), now) {
		t.Fatal("not confirmed")
	}
	if Delivered(c, a.State.Snapshot(), now.Add(73*time.Hour)) {
		t.Fatal("TTL")
	}
	_ = a.State.Track(2, []string{"offline"}, now)
	_ = a.State.Reconcile(nil, now)
	if len(a.State.Snapshot().Pending) != 0 || !a.State.Snapshot().Delivered["offline"].IsZero() {
		t.Fatal("offline misconfirmed")
	}
	for i := 0; i < 3; i++ {
		ok, e := a.State.ReserveX("list", now)
		if e != nil || ok != (i < 2) {
			t.Fatal(i, ok, e)
		}
	}
	ok, e := a.State.ReserveX("list", now.Add(25*time.Hour))
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
}
func TestEvidenceBudgetAndModelGrounding(t *testing.T) {
	items := []Candidate{}
	for i := 0; i < 80; i++ {
		items = append(items, Candidate{ID: i + 1, Title: strings.Repeat("界", 300), URL: fmt.Sprintf("http://example.test/%d", i), Excerpt: strings.Repeat("文", 1200), Section: "资讯"})
	}
	b := Evidence(items)
	if len([]rune(string(b))) > 28000 || !json.Valid(b) {
		t.Fatal("evidence budget")
	}
	var selected []Candidate
	_ = json.Unmarshal(b, &selected)
	for _, c := range selected {
		if len([]rune(c.Excerpt)) > 800 {
			t.Fatal("excerpt budget")
		}
	}
	ev, e := DecodeEvents("<analysis>reason</analysis>\n```json\n{\"items\":[{\"candidate_ids\":[1,999],\"title\":\"事实 https://invented.test/lie\"}]}\n```")
	if e != nil {
		t.Fatal(e)
	}
	out := grounded(ev, items, []Section{{Name: "资讯", MaxItems: 10}}, true, 10)
	if len(out) != 1 || len(out[0].CandidateIDs) != 1 || strings.Contains(out[0].Title, "http") {
		t.Fatal(out)
	}
	group := RoundRobin([][]Candidate{{{ID: 1}, {ID: 2}, {ID: 3}}, {{ID: 4}}, {{ID: 5}}}, 3)
	if len(group) != 3 || group[2].ID != 5 {
		t.Fatal("last section starved")
	}
}
func TestImageCompressionAndPushLimits(t *testing.T) {
	im := image.NewNRGBA(image.Rect(0, 0, 1600, 1200))
	var b bytes.Buffer
	_ = png.Encode(&b, im)
	jpg, e := CompressImage(b.Bytes())
	if e != nil || len(jpg) > 300<<10 {
		t.Fatal(e, len(jpg))
	}
	cfg, e := jpeg.DecodeConfig(bytes.NewReader(jpg))
	if e != nil || max(cfg.Width, cfg.Height) > 1080 {
		t.Fatal(cfg, e)
	}
	decoded, _ := jpeg.Decode(bytes.NewReader(jpg))
	r, g, blue, _ := decoded.At(0, 0).RGBA()
	if r < 65000 || g < 65000 || blue < 65000 {
		t.Fatal("transparent image not white")
	}
	pal := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.White, color.Black})
	b.Reset()
	_ = gif.Encode(&b, pal, nil)
	if _, e = CompressImage(b.Bytes()); e != nil {
		t.Fatal("GIF first frame", e)
	}
	p := external.PushRequest{Nodes: []external.Node{{Images: make([]string, 16)}}}
	for i := range p.Nodes[0].Images {
		p.Nodes[0].Images[i] = "base64://YQ=="
	}
	if ValidatePush(p) == nil {
		t.Fatal("image count")
	}
	p.Nodes[0].Images = []string{"base64://" + base64.StdEncoding.EncodeToString(make([]byte, (2<<20)+1))}
	if ValidatePush(p) == nil {
		t.Fatal("image size")
	}
	p.Nodes = nil
	p.Summary = json.RawMessage(`{"img":"data:image/png;base64,xx"}`)
	if ValidatePush(p) == nil {
		t.Fatal("archive image")
	}
	p.Summary = nil
	p.FallbackText = strings.Repeat("x", (16<<20)+1)
	if ValidatePush(p) == nil {
		t.Fatal("body size")
	}
}
func TestMockEndToEndAndUnifiedImages(t *testing.T) {
	a := appFixture(t, true)
	dir := t.TempDir()
	text, e := a.Execute(t.Context(), "fixture:manual:1", "manual", true, dir)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(text, "预览完成") {
		t.Fatal(text)
	}
	for _, file := range []string{"briefing.json", "briefing.md", "image-01.jpg"} {
		if _, e = os.Stat(filepath.Join(dir, file)); e != nil {
			t.Fatal(file, e)
		}
	}
	if len(a.State.Snapshot().Delivered) != 0 || len(a.State.Snapshot().Pending) != 0 {
		t.Fatal("dry-run delivery effect")
	}
	x := a.State.Snapshot().X
	for _, times := range x {
		if len(times) != 1 {
			t.Fatal("429 not counted")
		}
	}
	// Cloud uses one model stage, bounded article evidence, and never fetches images.
	b := appFixture(t, false)
	cfg := b.State.Snapshot().Config
	cfg.Sources = []Source{{Name: "mock", Kind: "rss", URL: b.Env.LLMBase[:len(b.Env.LLMBase)-3] + "/rss"}}
	p, _, err := b.Generate(t.Context(), cfg, "cloud:manual:1", "manual")
	if err != nil {
		t.Fatal(err)
	}
	if p.ItemCount == 0 || len(p.Nodes) <= p.ItemCount || p.Nodes[0].Text != "📋 概览" {
		t.Fatal("overview nodes missing", p.ItemCount, len(p.Nodes))
	}
	for _, n := range p.Nodes[len(p.Nodes)-p.ItemCount:] {
		if len(n.Images) == 0 {
			t.Fatal("unified manual brief omitted images")
		}
	}
}
func TestHTTPAsyncDedupeAndPullReplay(t *testing.T) {
	a := appFixture(t, false)
	a.Env.Token = "fixture-token"
	var modelCalls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/runs"):
			fmt.Fprint(w, `{"runs":[]}`)
		case strings.Contains(r.URL.Path, "/rss"):
			fmt.Fprintf(w, `<rss><channel><item><title>A</title><link>http://example.test/a</link><pubDate>%s</pubDate></item></channel></rss>`, time.Now().Format(time.RFC1123Z))
		case strings.Contains(r.URL.Path, "chat/completions"):
			if modelCalls.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"items\":[]}"}}]}`)
		}
	}))
	defer upstream.Close()
	a.Env.LLMBase = upstream.URL
	a.Client = external.New(upstream.URL, "cloud-briefing", "fixture-token")
	a.Runner.Client = a.Client
	a.Apply(external.Sync{Enabled: true, ConfigVersion: 1, ConfigValues: map[string]any{"sources": []Source{{Kind: "rss", URL: upstream.URL + "/rss"}}, "fetch_article": false, "enable_images": false}})
	h := a.Runner.Handler()
	for range 2 {
		w := httptest.NewRecorder()
		start := time.Now()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/actions/run_now", strings.NewReader(`{"command_id":4}`)))
		if w.Code != 200 || time.Since(start) > time.Second {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("not started")
	}
	if _, e := a.Command(t.Context(), external.Command{ID: 5, ActionID: "run_now"}); e == nil {
		t.Fatal("busy lock")
	}
	close(release)
	a.wg.Wait()
	if modelCalls.Load() != 1 {
		t.Fatal("duplicate")
	}
	// Reopening the SDK state retains the HTTP acknowledgement, even when a pull replay arrives.
	ctx, cancel := context.WithCancel(t.Context())
	var sideEffects atomic.Int32
	var heartbeats atomic.Int32
	bot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "finish") {
			fmt.Fprint(w, `{"saved":true}`)
			cancel()
			return
		}
		if strings.Contains(r.URL.Path, "heartbeat") {
			if heartbeats.Add(1) > 3 {
				cancel()
			}
		}
		_ = json.NewEncoder(w).Encode(external.Sync{Enabled: true, ConfigVersion: 1, PendingCommands: []external.Command{{ID: 4, ActionID: "run_now"}, {ID: 6, ActionID: "run_now"}}})
	}))
	defer bot.Close()
	runner := external.Runner{StateFile: a.Runner.StateFile, Client: external.New(bot.URL, "cloud", "fixture-token"), HeartbeatInterval: time.Millisecond, HandleCommand: func(context.Context, external.Command) (string, error) { sideEffects.Add(1); return "done", nil }}
	if e := runner.Run(ctx); e != nil {
		t.Fatal(e)
	}
	cancel()
	if sideEffects.Load() != 1 {
		t.Fatal(sideEffects.Load())
	}
}
func TestSourceTestBudgetAndSecrets(t *testing.T) {
	a := appFixture(t, false)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	cfg := a.State.Snapshot().Config
	cfg.Sources = []Source{{Kind: "rss", URL: slow.URL}}
	_ = a.State.edit(func(d *Disk) { d.Config = cfg })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	text := a.TestSources(ctx)
	if !strings.Contains(text, "超时") || time.Since(start) > time.Second {
		t.Fatal(text)
	}
	var output bytes.Buffer
	h := external.NewRingLogHandler(slog.NewTextHandler(&output, nil))
	for _, secret := range []string{"fixture-llm-key", "fixture-search-key", "fixture-bearer", "fixture-plugin-token", "fixture-proxy-password"} {
		h.RegisterSecret(secret)
	}
	for range 20 {
		slog.New(h).Info("fixture-llm-key fixture-search-key fixture-bearer fixture-plugin-token fixture-proxy-password")
	}
	if len(h.Snapshot()) != 15 || strings.Contains(output.String(), "fixture-") {
		t.Fatal("log leak")
	}
}

func TestSearchAuthorizationAndCloudGrounding(t *testing.T) {
	a := appFixture(t, false)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Query().Get("tenant") != "demo" || r.URL.Query().Get("q") == "" {
			t.Error("query prefix lost")
		}
		if r.Header.Get("X-Subscription-Token") != "fixture-search" && r.Header.Get("Authorization") != "Bearer fixture-search" {
			t.Error("search auth")
		}
		fmt.Fprint(w, `{"web":{"results":[{"title":"搜索事实","url":"http://example.test/search"}]}}`)
	}))
	defer server.Close()
	a.Env.SearchURL = server.URL + "/search?tenant=demo"
	a.Env.SearchKey = "fixture-search"
	for _, provider := range []string{"brave", "openserp"} {
		a.Env.SearchProvider = provider
		cfg := a.State.Snapshot().Config
		cfg.SearchAPIURL = a.Env.SearchURL
		cfg.SearchAPIKey = a.Env.SearchKey
		cfg.SearchProvider = provider
		cfg.Sources = nil
		cfg.Topics = json.RawMessage(`["一","二","三","四","五","六","七"]`)
		items := a.collect(t.Context(), cfg)
		if len(items) != 1 || items[0].Section != "资讯" {
			t.Fatal(items)
		}
		events := grounded([]Event{{CandidateIDs: []int{items[0].ID}, Title: "事实"}}, items, Sections(cfg, Pool{}, false), false, cfg.MaxItems)
		if len(events) != 1 {
			t.Fatal("search not grounded")
		}
	}
	if requests.Load() != 12 {
		t.Fatal(requests.Load())
	}
}
func TestPushWaitsForReceiptAndDisabledSkips(t *testing.T) {
	a := appFixture(t, true)
	a.Env.Token = "fixture-token"
	var pushes atomic.Int32
	confirmed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugins/v1/runs":
			state := "unknown"
			if confirmed {
				state = "confirmed"
			}
			fmt.Fprintf(w, `{"runs":[{"id":7,"delivery_report":[{"state":%q}]}]}`, state)
		case "/api/plugins/v1/push":
			pushes.Add(1)
			fmt.Fprint(w, `{"run_id":7,"state":"accepted"}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	a.Client = external.New(server.URL, "hot", "fixture-token")
	if _, e := a.Execute(t.Context(), "hot:manual:1", "manual", false, ""); e != nil {
		t.Fatal(e)
	}
	if len(a.State.Snapshot().Delivered) != 0 || len(a.State.Snapshot().Pending) != 1 {
		t.Fatal("marked on acceptance")
	}
	confirmed = true
	if e := a.Reconcile(t.Context()); e != nil {
		t.Fatal(e)
	}
	if len(a.State.Snapshot().Delivered) == 0 || len(a.State.Snapshot().Pending) != 0 {
		t.Fatal("receipt missing")
	}
	a.Apply(external.Sync{Enabled: false, ConfigVersion: 2})
	if _, e := a.Execute(t.Context(), "hot:manual:2", "manual", false, ""); e == nil || pushes.Load() != 1 {
		t.Fatal("disabled push")
	}
	p := external.PushRequest{Summary: json.RawMessage(`{"text":"base64 编码技术资讯"}`)}
	if e := ValidatePush(p); e != nil {
		t.Fatal("ordinary text overblocked", e)
	}
}

func TestSingleDigitRSSDatesParseAndCollect(t *testing.T) {
	layouts := []string{
		"Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST",
		"2 Jan 2006 15:04:05 -0700", "2 Jan 2006 15:04:05 MST",
	}
	feeds := map[string]string{}
	sources := []Source{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, ok := feeds[r.URL.Path]
		if !ok {
			t.Error("unexpected feed", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		fmt.Fprint(w, raw)
	}))
	defer server.Close()
	now := time.Now().UTC()
	for day := 1; day <= 9; day++ {
		published := time.Date(now.Year(), now.Month(), day, 8, 0, 0, 0, time.UTC)
		for i, layout := range layouts {
			stamp := published.Format(layout)
			if got := parseDate(stamp); !got.Equal(published) {
				t.Fatalf("date %q: got %v want %v", stamp, got, published)
			}
			path := fmt.Sprintf("/%d/%d", day, i)
			raw := fmt.Sprintf(`<rss><channel><item><title>Article %d/%d</title><link>http://example.test%s</link><pubDate>%s</pubDate></item></channel></rss>`, day, i, path, stamp)
			parsed, err := ParseFeed([]byte(raw), Source{})
			if err != nil || len(parsed) != 1 || !parsed[0].Published.Equal(published) {
				t.Fatal("RSS date", stamp, parsed, err)
			}
			feeds[path] = raw
			// Keep every fixture within the source's freshness window on any test date.
			sources = append(sources, Source{Kind: "rss", URL: server.URL + path, MaxAgeHours: max(72, int(time.Since(published).Hours())+24)})
		}
	}
	for _, hot := range []bool{false, true} {
		a := appFixture(t, hot)
		cfg := a.State.Snapshot().Config
		cfg.Sources = sources
		if hot {
			a.Pool.Sections = []Section{{Name: "日期回归", MaxItems: 4, Sources: sources}}
		}
		items := a.collect(t.Context(), cfg)
		if len(items) != len(sources) {
			t.Fatalf("hot=%v: fresh single-digit articles discarded: got %d want %d", hot, len(items), len(sources))
		}
	}
	// Preserve the padded RFC1123 formats too.
	for _, stamp := range []string{"Mon, 07 Dec 2026 08:00:00 +0000", "Mon, 07 Dec 2026 08:00:00 GMT"} {
		if parseDate(stamp).IsZero() {
			t.Fatal("padded date regressed", stamp)
		}
	}
}

func TestDecodeConfigNullFields(t *testing.T) {
	for _, hot := range []bool{false, true} {
		a := appFixture(t, hot)
		prev := a.State.Snapshot().Config
		prev.LLMModel = "previous-model"
		prev.LLMAPIKey = "fixture-previous-key"
		prev.MaxItems = 7
		prev.MaxImages = 4
		prev.ExtraRSSURLs = []string{"http://example.test/feed"}
		if hot {
			prev.Topics = json.RawMessage(`[{"name":"覆盖板块","max_items":3}]`)
		} else {
			prev.Topics = json.RawMessage(`["原主题"]`)
		}
		var values map[string]any
		_ = json.Unmarshal([]byte(`{"llm_model":null,"llm_api_key":null,"max_items":null,"max_images":null,"schedule_times":null,"fetch_article":null,"enable_images":false}`), &values)
		before, _ := json.Marshal(values)
		got, err := DecodeConfig(prev, values, hot)
		if err != nil || got.LLMModel != "" || got.LLMAPIKey != "" || got.MaxItems != 7 || got.MaxImages != 4 || got.EnableImages || got.FetchArticle != prev.FetchArticle || !reflect.DeepEqual(got.ScheduleTimes, prev.ScheduleTimes) {
			t.Fatal("optional/ranged null", hot, got, err)
		}
		after, _ := json.Marshal(values)
		if !bytes.Equal(before, after) {
			t.Fatal("mutated input config")
		}
		_ = json.Unmarshal([]byte(`{"topics":null,"extra_rss_urls":null,"sources":null,"schedule_times":["10:45"]}`), &values)
		got, err = DecodeConfig(prev, values, hot)
		if err != nil || string(got.Topics) != "[]" || len(got.ExtraRSSURLs) != 0 || len(got.Sources) != 0 || got.ScheduleTimes[0] != "10:45" {
			t.Fatal("list null", hot, got, err)
		}
		if hot && Sections(got, a.Pool, true)[0].Name != a.Pool.Sections[0].Name {
			t.Fatal("null topics did not restore YAML pool")
		}
		if err = a.State.edit(func(d *Disk) { d.Config = prev }); err != nil {
			t.Fatal(err)
		}
		a.Apply(external.Sync{Enabled: true, ConfigVersion: 1, ConfigValues: values})
		if d := a.State.Snapshot(); !d.Enabled || string(d.Config.Topics) != "[]" || d.Config.ScheduleTimes[0] != "10:45" {
			t.Fatal("panel null update not applied", d)
		}
		for _, raw := range []string{`{"schedule_times":"bad"}`, `{"max_items":"abc"}`, `{"max_items":99}`, `{"max_images":99}`} {
			var invalid map[string]any
			_ = json.Unmarshal([]byte(raw), &invalid)
			if c, e := DecodeConfig(prev, invalid, hot); e == nil || !reflect.DeepEqual(c, prev) {
				t.Fatal("invalid config accepted or snapshot changed", raw, e)
			}
		}
		invalidPrev := prev
		invalidPrev.MaxItems = 99
		if _, err = DecodeConfig(invalidPrev, map[string]any{"max_items": nil}, hot); err == nil {
			t.Fatal("null bypassed range validation")
		}
	}
}

func TestCloudPayloadKeepsModelSectionsAndTotalLimit(t *testing.T) {
	a := appFixture(t, false)
	events := []Event{
		{Section: "不存在的证据", CandidateIDs: []int{999}, Title: "discard"},
		{Section: " AI 进展 ", CandidateIDs: []int{1}, Title: "模型发布"},
		{Section: "科技热点", CandidateIDs: []int{1, 2}, Title: "产品更新"},
		{Section: "游戏资讯", CandidateIDs: []int{3}, Title: "游戏发布"},
		{Section: "额外类别", CandidateIDs: []int{4}, Title: "exceeds total"},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rss":
			fmt.Fprint(w, "<rss><channel>")
			for i := 1; i <= 4; i++ {
				fmt.Fprintf(w, `<item><title>Article %d</title><link>http://example.test/%d</link><pubDate>%s</pubDate></item>`, i, i, time.Now().Format(time.RFC1123Z))
			}
			fmt.Fprint(w, "</channel></rss>")
		case "/chat/completions":
			raw, _ := json.Marshal(map[string]any{"items": events})
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(raw)}}}})
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer server.Close()
	a.Env.LLMBase = server.URL
	cfg := a.State.Snapshot().Config
	cfg.MaxItems = 3
	cfg.FetchArticle = false
	cfg.EnableImages = false
	cfg.Sources = []Source{{Kind: "rss", URL: server.URL + "/rss"}}
	cfg.Topics = json.RawMessage(`["AI 进展","科技热点","游戏资讯"]`)
	payload, _, err := a.Generate(t.Context(), cfg, "cloud:manual:category-test", "manual")
	if err != nil {
		t.Fatal(err)
	}
	var archive struct {
		Items []OutputItem `json:"items"`
	}
	if err = json.Unmarshal(payload.Summary, &archive); err != nil {
		t.Fatal(err)
	}
	want := []string{"AI 进展", "科技热点", "游戏资讯"}
	// 1 overview node + 3 section index nodes + 3 detail nodes.
	if payload.ItemCount != cfg.MaxItems || len(payload.Nodes) != 1+len(want)*2 || len(archive.Items) != len(want) {
		t.Fatal("total count", payload.ItemCount, len(payload.Nodes), len(archive.Items))
	}
	if payload.Nodes[0].Text != "📋 概览" || payload.Nodes[0].Name != payload.Title {
		t.Fatal("overview node mismatch", payload.Nodes[0])
	}
	for i, name := range want {
		indexNode := payload.Nodes[1+i]
		detailNode := payload.Nodes[1+len(want)+i]
		wantIndex := fmt.Sprintf("【%s】\n#%d %s", name, i+1, archive.Items[i].Title)
		wantDetailPrefix := fmt.Sprintf("#%d 【%s】%s", i+1, name, archive.Items[i].Title)
		if indexNode.Name != payload.Title || indexNode.Text != wantIndex || detailNode.Name != payload.Title || !strings.HasPrefix(detailNode.Text, wantDetailPrefix) || archive.Items[i].Section != name {
			t.Fatal("category layout mismatch", i, indexNode, detailNode, archive.Items[i].Section)
		}
	}
}

func TestGroundedCloudCategoriesAndHotQuotas(t *testing.T) {
	candidates := []Candidate{
		{ID: 1, Section: "资讯", Title: "one", URL: "http://example.test/one?utm_source=a"},
		{ID: 2, Section: "资讯", Title: "same", URL: "http://example.test/one?utm_source=b"},
		{ID: 3, Section: "其他池", Title: "two", URL: "http://example.test/two"},
		{ID: 4, Section: "资讯", Title: "three", URL: "http://example.test/three"},
	}
	events := []Event{
		{Section: "自定义类别" + strings.Repeat("长", 50), CandidateIDs: []int{1, 2, 999}},
		{Section: "重复新闻", CandidateIDs: []int{2}},
		{Section: " https://invented.test/category ", CandidateIDs: []int{3}},
		{Section: "超出总数", CandidateIDs: []int{4}},
	}
	sections := []Section{{Name: "资讯", MaxItems: 1}, {Name: "其他池", MaxItems: 1}}
	out := grounded(events, candidates, sections, false, 2)
	if len(out) != 2 || len(out[0].CandidateIDs) != 1 || len([]rune(out[0].Section)) != 40 || out[1].Section != "资讯" {
		t.Fatal("cloud grounding/category/limit", out)
	}
	hot := grounded([]Event{{Section: "模型类别", CandidateIDs: []int{1, 3}}, {Section: "又一类别", CandidateIDs: []int{4}}}, candidates, sections, true, 30)
	if len(hot) != 1 || hot[0].Section != "资讯" || !reflect.DeepEqual(hot[0].CandidateIDs, []int{1}) {
		t.Fatal("hot section/quota changed", hot)
	}
}

func TestSearchWithoutKeyOmitsAuthenticationHeaders(t *testing.T) {
	a := appFixture(t, false)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if _, ok := r.Header["Authorization"]; ok {
			t.Error("empty Bearer header sent")
		}
		if _, ok := r.Header["X-Subscription-Token"]; ok {
			t.Error("empty Brave token header sent")
		}
		fmt.Fprint(w, `{"web":{"results":[{"title":"无鉴权搜索","url":"http://example.test/search"}]}}`)
	}))
	defer server.Close()
	a.Env.SearchURL = server.URL
	a.Env.SearchKey = ""
	cfg := a.State.Snapshot().Config
	cfg.Sources = nil
	cfg.Topics = json.RawMessage(`["主题"]`)
	for _, provider := range []string{"brave", "openserp"} {
		a.Env.SearchProvider = provider
		cfg.SearchAPIURL = a.Env.SearchURL
		cfg.SearchAPIKey = ""
		cfg.SearchProvider = provider
		if items := a.collect(t.Context(), cfg); len(items) != 1 {
			t.Fatal("keyless gateway failed", provider, items)
		}
	}
	if requests.Load() != 2 {
		t.Fatal(requests.Load())
	}
}

func TestImageScalingAntialiasesFineStripes(t *testing.T) {
	im := image.NewGray(image.Rect(0, 0, 2160, 64))
	for y := 0; y < im.Bounds().Dy(); y++ {
		for x := 0; x < im.Bounds().Dx(); x++ {
			if x%2 == 1 {
				im.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, im); err != nil {
		t.Fatal(err)
	}
	b, err := CompressImage(raw.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	scaled, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	bounds := scaled.Bounds()
	if bounds.Dx() != 1080 || bounds.Dy() != 32 || len(b) > 300<<10 {
		t.Fatal(bounds, len(b))
	}
	sum := 0
	count := 0
	for x := 8; x < bounds.Dx()-8; x++ {
		v, _, _, _ := scaled.At(x, 16).RGBA()
		sum += int(v >> 8)
		count++
	}
	avg := sum / count
	if avg < 100 || avg > 155 {
		t.Fatalf("fine stripes aliased rather than blended: average=%d", avg)
	}
}

func TestImagePixelLimitAccepts12MPAnd16MP(t *testing.T) {
	for _, tc := range []struct {
		name   string
		w, h   int
		accept bool
	}{{"12MP", 4000, 3000, true}, {"16MP", 4000, 4000, true}, {"above16MP", 4001, 4000, false}} {
		t.Run(tc.name, func(t *testing.T) {
			im := image.NewGray(image.Rect(0, 0, tc.w, tc.h))
			var raw bytes.Buffer
			if err := png.Encode(&raw, im); err != nil {
				t.Fatal(err)
			}
			b, err := CompressImage(raw.Bytes())
			if !tc.accept {
				if err == nil {
					t.Fatal("accepted image above 16MP")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
			if err != nil || max(cfg.Width, cfg.Height) > 1080 || len(b) > 300<<10 {
				t.Fatal("compressed limits", cfg, len(b), err)
			}
		})
	}
}
