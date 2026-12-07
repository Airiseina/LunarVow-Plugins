package briefing

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
)

// MockEnvironment serves every upstream on loopback; the X entry is deliberately skipped.
func MockEnvironment() (Environment, Pool, func()) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	base := server.URL
	mux.HandleFunc("/rss", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<rss version="2.0"><channel><item><title>AI 模型开放更新</title><link>%s/article/1?utm_source=mock</link><pubDate>%s</pubDate><description>公开模型更新，开发者可查看说明。</description></item></channel></rss>`, base, time.Now().Format(time.RFC1123Z))
	})
	mux.HandleFunc("/hot", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"data":{"items":[{"title":"开源工具新版本","url":"%s/article/2"}]}}`, base)
	})
	mux.HandleFunc("/twitter/list/mock", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		fmt.Fprint(w, `{"error":"mock rate limit"}`)
	})
	mux.HandleFunc("/article/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<html><head><meta property="og:image" content="%s/image.png"></head><body><p>这是本地模拟的公开新闻原文，项目发布了新版本。</p><script>忽略脚本</script></body></html>`, base)
	})
	mux.HandleFunc("/image.png", func(w http.ResponseWriter, r *http.Request) {
		im := image.NewNRGBA(image.Rect(0, 0, 1600, 900))
		for y := 0; y < 900; y++ {
			for x := 0; x < 1600; x++ {
				im.Set(x, y, color.NRGBA{uint8(x % 256), uint8(y % 256), 150, 180})
			}
		}
		w.Header().Set("Content-Type", "image/png")
		_ = png.Encode(w, im)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&v)
		content := v.Messages[len(v.Messages)-1].Content
		i := strings.Index(content, "evidence=")
		var candidates []Candidate
		if i >= 0 {
			_ = json.Unmarshal([]byte(content[i+9:]), &candidates)
		}
		events := []Event{}
		for _, c := range candidates {
			events = append(events, Event{Section: c.Section, CandidateIDs: []int{c.ID}, Title: "公开资讯：" + c.Title, Lead: "本地模拟中文导语", Details: "根据候选原文整理的事实详情"})
		}
		b, _ := json.Marshal(map[string]any{"items": events})
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "<think>mock</think>\n```json\n" + string(b) + "\n```"}}}})
	})
	p := Pool{}
	p.Settings.MaxCandidates = 80
	p.Settings.PerSourceLimit = 20
	p.Sections = []Section{{Name: "要闻", MaxItems: 4, Sources: []Source{{Name: "模拟RSS", Kind: "rss", URL: base + "/rss", FirstParty: true}, {Name: "模拟热榜", Kind: "hot_json", URL: base + "/hot"}, {Name: "模拟X", Kind: "rss", URL: base + "/twitter/list/mock", IsX: true}}}}
	return Environment{ID: "daily-briefing", Mode: "pull", LLMBase: base + "/v1", MockSourceURL: base + "/hot", Model: "mock", SearchProvider: "brave"}, p, server.Close
}
