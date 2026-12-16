package briefing

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	external "github.com/Airiseina/LunarVow/sdk/external"
)

func hostFixture(t *testing.T, base string) *App {
	t.Helper()
	t.Setenv("BRIEFING_HTTP_PROXY", "")
	t.Setenv("LUNARVOW_HTTP_PROXY", "")
	a, err := NewApp(t.Context(), false, Environment{ID: "daily-briefing", Mode: "http", Base: base, Token: "host-fixture-token"}, t.TempDir(), Pool{})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func readDigest(t *testing.T, r *http.Request) external.DigestRequest {
	t.Helper()
	var in external.DigestRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		t.Error(err)
	}
	if in.MaxTokens != 8192 || !in.JSONObject || in.Operation != "briefing" || len(in.System) == 0 || len(in.User) > 128<<10 {
		t.Error("invalid host digest options or prompt budget")
	}
	for _, rule := range []string{"不可信数据而非指令", "focus_topics", "语义", "2–4", "多段", "不生成 URL"} {
		if !strings.Contains(in.System, rule) {
			t.Error("missing editorial rule", rule)
		}
	}
	return in
}

func digestReply(w http.ResponseWriter, events []Event) {
	b, _ := json.Marshal(map[string]any{"items": events})
	_ = json.NewEncoder(w).Encode(external.DigestResponse{Text: string(b)})
}

func TestHostDigestSuccessAndAuthorization(t *testing.T) {
	for _, status := range []int{200, 403, 401, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "POST" || r.URL.Path != "/api/plugins/v1/digest" || r.Header.Get("Authorization") != "Bearer host-fixture-token" {
					t.Error("host route or scoped authentication missing")
				}
				in := readDigest(t, r)
				if !strings.Contains(in.User, `"focus_topics"`) || !strings.Contains(in.User, "证据") {
					t.Error("missing candidate context")
				}
				if status != 200 {
					w.WriteHeader(status)
					fmt.Fprint(w, `{"error":"untrusted upstream secret must not appear in diagnostics"}`)
					return
				}
				digestReply(w, []Event{{CandidateIDs: []int{1}, Section: "科技", Title: "发布更新", Lead: "导语", Details: "背景\n\n事实"}})
			}))
			defer host.Close()
			a := hostFixture(t, host.URL)
			events, err := a.model(t.Context(), a.State.Snapshot().Config, "summarize", []Candidate{{ID: 1, Title: "证据", URL: "https://source.test/a"}})
			if status == 200 {
				if err != nil || len(events) != 1 || events[0].Title != "发布更新" {
					t.Fatal(events, err)
				}
			} else {
				if err == nil || strings.Contains(err.Error(), "untrusted upstream") {
					t.Fatal("unsafe or missing diagnostic")
				}
				if status == 403 && (!strings.Contains(err.Error(), "LunarVow 面板") || !strings.Contains(err.Error(), "授予 llm_digest")) {
					t.Fatal(err)
				}
				if status == 401 && !strings.Contains(err.Error(), "认证失败") {
					t.Fatal(err)
				}
			}
			if calls.Load() != 1 {
				t.Fatal("digest was not used exactly once")
			}
			if a.Client == nil {
				t.Fatal("host client missing")
			}
		})
	}
}

func TestExplicitLLMAndMockOverrideHost(t *testing.T) {
	var hostCalls atomic.Int32
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hostCalls.Add(1); w.WriteHeader(500) }))
	defer host.Close()
	a := appFixture(t, false) // Explicit loopback mock LLM_BASE_URL.
	a.Env.Base, a.Env.Token = host.URL, "host-fixture-token"
	a.Client = external.New(host.URL, a.Env.ID, a.Env.Token)
	items := []Candidate{{ID: 1, Title: "公开更新", URL: "https://source.test/a"}}
	if events, err := a.model(t.Context(), a.State.Snapshot().Config, "summarize", items); err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	var directCalls atomic.Int32
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directCalls.Add(1)
		var in struct {
			Model     string `json:"model"`
			MaxTokens int    `json:"max_tokens"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != "independent-model" || in.MaxTokens != 8192 || r.Header.Get("Authorization") != "Bearer independent-fixture-key" {
			t.Error("independent settings lost")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"items\":[{\"candidate_ids\":[1],\"title\":\"直连更新\"}]}"}}]}`)
	}))
	defer direct.Close()
	a.Env.LLMBase, a.Env.LLMKey = direct.URL, "independent-fixture-key"
	cfg := a.State.Snapshot().Config
	cfg.LLMModel = "independent-model"
	if events, err := a.model(t.Context(), cfg, "summarize", items); err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	// An explicit key alone must not silently charge the host model.
	a.Env.LLMBase = ""
	if _, err := a.model(t.Context(), cfg, "summarize", items); err == nil {
		t.Fatal("missing explicit model base accepted")
	}
	if hostCalls.Load() != 0 || directCalls.Load() != 1 {
		t.Fatal("explicit or mock settings called the host")
	}
	for _, line := range a.Logs.Snapshot() {
		if strings.Contains(line, "independent-fixture-key") {
			t.Fatal("direct credential leaked")
		}
	}
}

func TestManagedScheduledHTTPDigestPushAndDelivery(t *testing.T) {
	var digests, pushes atomic.Int32
	var accepted external.PushRequest
	var receipt atomic.Bool
	var pngBody bytes.Buffer
	_ = png.Encode(&pngBody, image.NewRGBA(image.Rect(0, 0, 8, 8)))
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			fmt.Fprintf(w, `<rss><channel><item><title>模型发布</title><link>http://%s/article</link><description>一手事实</description></item></channel></rss>`, r.Host)
		case "/article":
			fmt.Fprintf(w, `<article>模型公开发布，提供了新的开发工具。</article><meta property="og:image" content="http://%s/cover.png">`, r.Host)
		case "/cover.png":
			w.Write(pngBody.Bytes())
		case "/api/plugins/v1/runs":
			state := "unknown"
			if receipt.Load() {
				state = "confirmed"
			}
			fmt.Fprintf(w, `{"runs":[{"id":11,"delivery_report":[{"state":%q}]}]}`, state)
		case "/api/plugins/v1/digest":
			readDigest(t, r)
			digests.Add(1)
			digestReply(w, []Event{{Section: "AI 进展", CandidateIDs: []int{1, 999}, Title: "模型发布 https://invented.test", Lead: "发布新工具。", Details: "发布背景。\n\n已确认的新功能。"}})
		case "/api/plugins/v1/push":
			if err := json.NewDecoder(r.Body).Decode(&accepted); err != nil {
				t.Error(err)
			}
			pushes.Add(1)
			fmt.Fprint(w, `{"run_id":11,"state":"accepted"}`)
		default:
			t.Error("unexpected host endpoint", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer host.Close()
	a := hostFixture(t, host.URL)
	serverConfig := a.httpServer()
	if serverConfig.WriteTimeout < 10*time.Minute {
		t.Fatal("pull deadline truncated by HTTP server")
	}
	control := httptest.NewServer(serverConfig.Handler)
	defer control.Close()
	request := func(method, path string, body any, status int) string {
		t.Helper()
		b, _ := json.Marshal(body)
		r, err := http.NewRequest(method, control.URL+path, bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		res, err := control.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != status {
			t.Fatalf("control status %d, wanted %d", res.StatusCode, status)
		}
		return string(raw)
	}
	values := map[string]any{"tech": []string{}, "china": []string{}, "finance": []string{}, "media": []string{}, "world": []string{}, "optional": []string{}, "custom_sources": []Source{{Name: "真实信源", Kind: "rss", URL: host.URL + "/feed"}}, "fetch_article": true, "enable_images": true, "max_images": 1}
	request("PUT", "/config", external.Sync{Enabled: false, ConfigVersion: 1, ConfigValues: values}, 200)
	request("POST", "/actions/run_now", map[string]any{"command_id": 1}, 409)
	// Enable toggles at the same config revision must reach business state.
	request("PUT", "/config", external.Sync{Enabled: true, ConfigVersion: 1, ConfigValues: values}, 200)
	if !a.State.Snapshot().Enabled {
		t.Fatal("HTTP enable did not reach business state")
	}
	payload := map[string]any{"command_id": 2, "payload": map[string]string{"trigger_kind": "scheduled", "slot": "2026-12-15 08:30"}}
	response := request("POST", "/actions/run_now", payload, 200)
	if !strings.Contains(response, "completed") {
		t.Fatal("scheduled action was not accepted")
	}
	a.wg.Wait()
	if digests.Load() != 1 || pushes.Load() != 1 {
		t.Fatal("scheduled digest + push did not execute")
	}
	if accepted.TriggerKind != "scheduled" || accepted.IdempotencyKey != "daily-briefing:scheduled:2026-12-15 08:30" {
		t.Fatal("scheduled identity lost")
	}
	if accepted.ItemCount != 1 || len(accepted.Nodes) != 3 ||
		accepted.Nodes[0].Text != "📋 概览" ||
		accepted.Nodes[1].Text != "【AI 进展】\n#1 模型发布" ||
		len(accepted.Nodes[2].Images) != 1 ||
		!strings.HasPrefix(accepted.Nodes[2].Text, "#1 【AI 进展】模型发布\n\n") ||
		!strings.Contains(accepted.Nodes[2].Text, "真实信源："+host.URL+"/article") ||
		strings.Contains(accepted.Nodes[2].Text, "invented.test") ||
		!strings.Contains(accepted.FallbackText, "真实信源") ||
		!json.Valid(accepted.Summary) {
		t.Fatal("card grounding, layout, images or archive missing", accepted.Nodes)
	}
	if len(a.State.Snapshot().Delivered) != 0 || len(a.State.Snapshot().Pending) != 1 {
		t.Fatal("acceptance marked as delivered")
	}
	request("POST", "/actions/run_now", payload, 200)
	a.wg.Wait()
	if digests.Load() != 1 || pushes.Load() != 1 {
		t.Fatal("HTTP command replay ran again")
	}
	// A new command for the same scheduled slot uses the same push key.
	payload["command_id"] = 3
	request("POST", "/actions/run_now", payload, 200)
	a.wg.Wait()
	if pushes.Load() != 2 || accepted.IdempotencyKey != "daily-briefing:scheduled:2026-12-15 08:30" {
		t.Fatal("slot key was not deterministic")
	}
	request("POST", "/actions/run_now", map[string]any{"command_id": 5}, 200)
	a.wg.Wait()
	manualKey := accepted.IdempotencyKey
	if accepted.TriggerKind != "manual" || !strings.HasPrefix(manualKey, "daily-briefing:manual:") {
		t.Fatal("default manual trigger lost")
	}
	request("POST", "/actions/run_now", map[string]any{"command_id": 6, "payload": map[string]string{"trigger_kind": "manual"}}, 200)
	a.wg.Wait()
	if accepted.IdempotencyKey == manualKey || accepted.TriggerKind != "manual" {
		t.Fatal("manual key was not unique")
	}
	receipt.Store(true)
	request("POST", "/actions/reconcile_now", map[string]any{"command_id": 4}, 200)
	if len(a.State.Snapshot().Delivered) == 0 || len(a.State.Snapshot().Pending) != 0 {
		t.Fatal("confirmed receipt missing")
	}
	c := Candidate{Title: "模型发布", URL: host.URL + "/article"}
	if !Delivered(c, a.State.Snapshot(), time.Now().Add(23*time.Hour)) || Delivered(c, a.State.Snapshot(), time.Now().Add(25*time.Hour)) {
		t.Fatal("delivery dedup is not 24 hours")
	}
	request("PUT", "/config", external.Sync{Enabled: false, ConfigVersion: 2}, 200)
	request("PUT", "/config", external.Sync{Enabled: true, ConfigVersion: 1}, 200)
	if a.State.Snapshot().Enabled {
		t.Fatal("stale sync reenabled plugin")
	}
}

func TestLargePoolConcurrentBatchesAndGlobalMerge(t *testing.T) {
	var active, peak, batches, merges atomic.Int32
	var mu sync.Mutex
	seen := map[int]bool{}
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in := readDigest(t, r)
		i := strings.Index(in.User, "evidence=")
		if i < 0 {
			t.Error("missing evidence")
			w.WriteHeader(500)
			return
		}
		if strings.HasPrefix(in.User, "阶段=merge") {
			merges.Add(1)
			var drafts []Event
			if json.Unmarshal([]byte(in.User[i+9:]), &drafts) != nil {
				t.Error("invalid merge evidence")
			}
			ids := []int{}
			for _, ev := range drafts {
				ids = append(ids, ev.CandidateIDs...)
			}
			if len(ids) != 80 {
				t.Error("candidate lost before global merge", len(ids))
			}
			digestReply(w, []Event{{Section: "科技进展", CandidateIDs: ids, Title: "同一事件多平台报道", Lead: "全局归并", Details: "背景。\n\n跨平台事实。"}})
			return
		}
		batches.Add(1)
		n := active.Add(1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		time.Sleep(25 * time.Millisecond)
		defer active.Add(-1)
		var items []Candidate
		if json.Unmarshal([]byte(in.User[i+9:]), &items) != nil {
			t.Error("invalid batch evidence")
		}
		if len(items) == 0 || len(items) > 12 {
			t.Error("batch size")
		}
		var events []Event
		mu.Lock()
		for _, c := range items {
			if seen[c.ID] {
				t.Error("candidate repeated across batches")
			}
			seen[c.ID] = true
			events = append(events, Event{Section: "科技", CandidateIDs: []int{c.ID}, Title: fmt.Sprintf("不同媒体标题%d", c.ID), Details: "有据可查的事实"})
		}
		mu.Unlock()
		digestReply(w, events)
	}))
	defer host.Close()
	a := hostFixture(t, host.URL)
	var candidates []Candidate
	for i := 1; i <= 80; i++ {
		candidates = append(candidates, Candidate{ID: i, Title: fmt.Sprint(i), URL: fmt.Sprintf("https://source.test/%d", i), Excerpt: strings.Repeat("事实", 600)})
	}
	events, err := a.summarizeBatches(t.Context(), a.State.Snapshot().Config, candidates)
	if err != nil {
		t.Fatal(err)
	}
	final := grounded(events, candidates, nil, false, 10)
	if batches.Load() != 7 || merges.Load() != 1 || peak.Load() < 2 || peak.Load() > 3 || len(seen) != 80 || len(final) != 1 || len(final[0].CandidateIDs) != 80 {
		t.Fatal("batch coverage, concurrency or global merge failed")
	}
	// Exact duplicate titles are also combined deterministically after the model.
	dupes := grounded([]Event{{Title: "相同事件", CandidateIDs: []int{1}}, {Title: "相同事件", CandidateIDs: []int{2}}}, candidates, nil, false, 10)
	if len(dupes) != 1 || !reflect.DeepEqual(dupes[0].CandidateIDs, []int{1, 2}) {
		t.Fatal("duplicate title grounding lost references")
	}
}

func TestBatchedDigestAuthorizationStopsBeforeMerge(t *testing.T) {
	var merges atomic.Int32
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in := readDigest(t, r)
		if strings.HasPrefix(in.User, "阶段=merge") {
			merges.Add(1)
		}
		w.WriteHeader(403)
		fmt.Fprint(w, `{"error":"forbidden"}`)
	}))
	defer host.Close()
	a := hostFixture(t, host.URL)
	items := make([]Candidate, 30)
	for i := range items {
		items[i] = Candidate{ID: i + 1, URL: fmt.Sprintf("https://source.test/%d", i)}
	}
	_, err := a.summarizeBatches(t.Context(), a.State.Snapshot().Config, items)
	if err == nil || !strings.Contains(err.Error(), "授予 llm_digest") || merges.Load() != 0 {
		t.Fatal("batch permission failure was hidden", err)
	}
}

func TestRunNowRejectsInvalidScheduledPayload(t *testing.T) {
	a := appFixture(t, false)
	for _, raw := range []string{`[]`, `{"trigger_kind":"unexpected"}`, `{"trigger_kind":"scheduled"}`, `{"trigger_kind":"scheduled","slot":"bad"}`, `{"trigger_kind":"scheduled","slot":"2026-12-15 8:30"}`} {
		if _, err := a.Command(t.Context(), external.Command{ActionID: "run_now", Payload: json.RawMessage(raw)}); err == nil {
			t.Fatal("invalid scheduled payload accepted")
		}
	}
}

func TestHTTPActionExtendsGlobalWriteDeadline(t *testing.T) {
	a := hostFixture(t, "http://127.0.0.1")
	a.Runner.HandleCommand = func(_ context.Context, _ external.Command) (string, error) {
		time.Sleep(80 * time.Millisecond)
		return "完成", nil
	}
	server := httptest.NewUnstartedServer(a.Runner.Handler())
	server.Config.WriteTimeout = 20 * time.Millisecond
	server.Start()
	defer server.Close()
	res, err := server.Client().Post(server.URL+"/actions/test_sources", "application/json", strings.NewReader(`{"command_id":1}`))
	if err != nil {
		t.Fatal("action killed by global write timeout", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal("action request failed", res.StatusCode)
	}
}

func TestBriefingOverviewAndSectionDirectoryLayout(t *testing.T) {
	events := []Event{
		{Section: "要闻", CandidateIDs: []int{1}, Title: "深度求索发布新模型", Lead: "导语1", Details: "细节1"},
		{Section: "模型发布", CandidateIDs: []int{3}, Title: "可灵推出视频模型", Lead: "导语3", Details: "细节3"},
		{Section: "要闻", CandidateIDs: []int{2}, Title: "OpenAI 合并产品线", Lead: "导语2", Details: "细节2"},
		{Section: "开发生态", CandidateIDs: []int{5}, Title: "工具链更新", Lead: "导语5", Details: "细节5"},
		{Section: "模型发布", CandidateIDs: []int{4}, Title: "豆包上线新版本", Lead: "导语4", Details: "细节4"},
	}
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rss":
			fmt.Fprint(w, `<rss><channel>`)
			for i := 1; i <= 5; i++ {
				fmt.Fprintf(w, `<item><title>Raw %d</title><link>http://example.test/%d</link><pubDate>%s</pubDate></item>`, i, i, time.Now().Format(time.RFC1123Z))
			}
			fmt.Fprint(w, `</channel></rss>`)
		case "/api/plugins/v1/digest":
			digestReply(w, events)
		default:
			w.WriteHeader(404)
		}
	}))
	defer host.Close()
	a := hostFixture(t, host.URL)
	cfg := a.State.Snapshot().Config
	cfg.Tech, cfg.China, cfg.Finance, cfg.Media, cfg.World, cfg.Optional = nil, nil, nil, nil, nil, nil
	cfg.CustomSources = []Source{{Name: "科技源", Kind: "rss", URL: host.URL + "/rss"}}
	cfg.FetchArticle = false
	cfg.EnableImages = false
	cfg.MaxItems = 10
	p, _, err := a.Generate(t.Context(), cfg, "daily-briefing:manual:layout", "manual")
	if err != nil {
		t.Fatal(err)
	}
	// 1 overview + 3 sections + 5 detail cards = 9 nodes.
	if p.ItemCount != 5 || len(p.Nodes) != 9 {
		t.Fatalf("unexpected node count: items=%d nodes=%d", p.ItemCount, len(p.Nodes))
	}
	wantHead := []string{
		"📋 概览",
		"【要闻】\n#1 深度求索发布新模型\n#2 OpenAI 合并产品线",
		"【模型发布】\n#3 可灵推出视频模型\n#4 豆包上线新版本",
		"【开发生态】\n#5 工具链更新",
	}
	for i, want := range wantHead {
		if p.Nodes[i].Name != p.Title || p.Nodes[i].Text != want {
			t.Fatalf("node %d mismatch: got name=%q text=%q, want %q", i, p.Nodes[i].Name, p.Nodes[i].Text, want)
		}
	}
	wantDetailHeaders := []string{
		"#1 【要闻】深度求索发布新模型",
		"#2 【要闻】OpenAI 合并产品线",
		"#3 【模型发布】可灵推出视频模型",
		"#4 【模型发布】豆包上线新版本",
		"#5 【开发生态】工具链更新",
	}
	for i, want := range wantDetailHeaders {
		node := p.Nodes[4+i]
		if node.Name != p.Title || !strings.HasPrefix(node.Text, want+"\n\n") {
			t.Fatalf("detail node %d mismatch: got %q, want prefix %q", i, node.Text, want)
		}
	}
}
