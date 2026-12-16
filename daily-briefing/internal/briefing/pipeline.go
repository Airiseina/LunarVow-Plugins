package briefing

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	external "github.com/Airiseina/LunarVow/sdk/external"
	xdraw "golang.org/x/image/draw"
)

type Event struct {
	Section      string `json:"section"`
	CandidateIDs []int  `json:"candidate_ids"`
	Title        string `json:"title"`
	Lead         string `json:"lead"`
	Details      string `json:"details"`
}
type OutputItem struct {
	Section string   `json:"section"`
	Title   string   `json:"title"`
	Lead    string   `json:"lead"`
	Details string   `json:"details"`
	Links   []string `json:"links"`
}

func Evidence(items []Candidate) json.RawMessage {
	out := []Candidate{}
	for _, it := range items {
		it.Images = nil
		it.Title = Clip(it.Title, 300)
		it.Source = Clip(it.Source, 100)
		it.Section = Clip(it.Section, 40)
		it.Topic = Clip(it.Topic, 100)
		it.URL = Clip(it.URL, 2048)
		it.Excerpt = Clip(it.Excerpt, 800)
		next := append(append([]Candidate{}, out...), it)
		b, _ := json.Marshal(next)
		if len([]rune(string(b))) > 28000 {
			it.Excerpt = Clip(it.Excerpt, 160)
			next = append(append([]Candidate{}, out...), it)
			b, _ = json.Marshal(next)
		}
		if len([]rune(string(b))) > 28000 {
			break
		}
		out = next
	}
	b, _ := json.Marshal(out)
	return b
}

var hiddenThought = regexp.MustCompile(`(?is)<(think|analysis)>.*?</(think|analysis)>`)
var generatedURL = regexp.MustCompile(`(?i)https?://[^\s<>\[\]（）()"']+`)

func cleanModel(s string, n int) string {
	return Clip(strings.TrimSpace(generatedURL.ReplaceAllString(s, "")), n)
}
func DecodeEvents(raw string) ([]Event, error) {
	raw = strings.TrimSpace(hiddenThought.ReplaceAllString(raw, ""))
	if strings.HasPrefix(raw, "```") {
		if i := strings.IndexByte(raw, '\n'); i >= 0 {
			raw = raw[i+1:]
		}
		raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "```"))
	}
	start := strings.IndexByte(raw, '{')
	end := strings.LastIndexByte(raw, '}')
	if start < 0 || end < start {
		return nil, errors.New("模型未返回有效 JSON")
	}
	var v struct {
		Items []Event `json:"items"`
	}
	if json.Unmarshal([]byte(raw[start:end+1]), &v) != nil {
		return nil, errors.New("模型 JSON 结构无效")
	}
	return v.Items, nil
}
func (a *App) model(ctx context.Context, c Config, phase string, items []Candidate) ([]Event, error) {
	return a.edit(ctx, c, phase, Evidence(items))
}

func (a *App) edit(ctx context.Context, c Config, phase string, evidence json.RawMessage) ([]Event, error) {
	sys, user := a.editorPrompt(c, phase, evidence)
	if a.Env.LLMBase == "" && a.Env.LLMKey == "" && c.LLMAPIKey == "" && a.Env.Base != "" && a.Env.Token != "" {
		out, err := a.Client.Digest(ctx, external.DigestRequest{System: sys, User: user, MaxTokens: 8192, JSONObject: true, Operation: "briefing"})
		if err != nil {
			var api *external.APIError
			if errors.As(err, &api) {
				if api.StatusCode == http.StatusForbidden {
					return nil, errors.New("宿主拒绝模型总结，请在 LunarVow 面板为本插件授予 llm_digest 能力")
				}
				if api.StatusCode == http.StatusUnauthorized {
					return nil, errors.New("宿主模型认证失败，请在 LunarVow 面板检查插件启用状态并重新生成插件 Token")
				}
			}
			return nil, errors.New("宿主 llm_digest 总结失败，请检查 LunarVow 面板模型配置与服务状态")
		}
		return DecodeEvents(out.Text)
	}
	u, e := url.Parse(a.Env.LLMBase)
	if e != nil || !ValidURL(a.Env.LLMBase) {
		return nil, errors.New("模型地址无效，请连接 LunarVow 宿主或显式配置独立 LLM_BASE_URL")
	}
	if !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/chat/completions") {
		u.Path = strings.TrimRight(u.Path, "/") + "/chat/completions"
	}
	model := a.Env.Model
	if c.LLMModel != "" {
		model = c.LLMModel
	}
	key := a.Env.LLMKey
	if c.LLMAPIKey != "" {
		key = c.LLMAPIKey
	}
	a.Logs.RegisterSecret(key)
	payload := map[string]any{"model": model, "messages": []map[string]string{{"role": "system", "content": sys}, {"role": "user", "content": user}}, "temperature": 0.2, "max_tokens": 8192, "response_format": map[string]string{"type": "json_object"}}
	b, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "POST", u.String(), bytes.NewReader(b))
	if e != nil {
		return nil, errors.New("模型请求失败")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	res, e := a.webFor(c, a.Env.LLMBase, false).Do(req)
	if e != nil {
		return nil, errors.New("模型连接失败")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("模型 HTTP %d", res.StatusCode)
	}
	b, e = io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if e != nil || len(b) > 2<<20 {
		return nil, errors.New("模型响应超过限制")
	}
	var v struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(b, &v) != nil || len(v.Choices) == 0 {
		return nil, errors.New("模型响应无效")
	}
	return DecodeEvents(v.Choices[0].Message.Content)
}
func grounded(events []Event, candidates []Candidate, sections []Section, hot bool, maxItems int) []Event {
	known := map[int]Candidate{}
	for _, c := range candidates {
		known[c.ID] = c
	}
	limits := map[string]int{}
	for _, s := range sections {
		limits[s.Name] = s.MaxItems
	}
	used := map[string]bool{}
	counts := map[string]int{}
	titles := map[string]int{}
	out := []Event{}
	for _, ev := range events {
		ids := []int{}
		section := ""
		seen := map[int]bool{}
		seenURLs := map[string]bool{}
		for _, id := range ev.CandidateIDs {
			it, ok := known[id]
			if !ok || seen[id] || used[CanonicalURL(it.URL)] || (!hot && seenURLs[CanonicalURL(it.URL)]) {
				continue
			}
			if section == "" {
				section = it.Section
			}
			if hot && it.Section != section {
				continue
			}
			ids = append(ids, id)
			seen[id] = true
			seenURLs[CanonicalURL(it.URL)] = true
		}
		if len(ids) == 0 {
			continue
		}
		ev.Title = cleanModel(ev.Title, 300)
		if ev.Title == "" {
			ev.Title = cleanModel(known[ids[0]].Title, 300)
		}
		titleKey := NormalTitle(ev.Title)
		if hot {
			titleKey = section + ":" + titleKey
		}
		if idx, ok := titles[titleKey]; ok && ev.Title != "" {
			out[idx].CandidateIDs = append(out[idx].CandidateIDs, ids...)
			for _, id := range ids {
				used[CanonicalURL(known[id].URL)] = true
			}
			continue
		}
		if (hot && counts[section] >= limits[section]) || (!hot && len(out) >= maxItems) {
			continue
		}
		ev.CandidateIDs = ids
		if hot {
			ev.Section = section
		} else {
			ev.Section = cleanModel(ev.Section, 40)
			if ev.Section == "" {
				ev.Section = "资讯"
			}
		}
		ev.Lead = cleanModel(ev.Lead, 800)
		ev.Details = cleanModel(ev.Details, 2000)
		titles[titleKey] = len(out)
		out = append(out, ev)
		counts[section]++
		for _, id := range ids {
			used[CanonicalURL(known[id].URL)] = true
		}
	}
	return out
}
func CompressImage(b []byte) ([]byte, error) {
	cfg, _, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 16000000 {
		return nil, errors.New("图片尺寸无效")
	}
	im, _, e := image.Decode(bytes.NewReader(b))
	if e != nil {
		return nil, errors.New("图片解码失败")
	}
	w, h := cfg.Width, cfg.Height
	ratio := float64(1080) / float64(max(w, h))
	if ratio < 1 {
		w = max(1, int(float64(w)*ratio))
		h = max(1, int(float64(h)*ratio))
	}
	for {
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
		xdraw.BiLinear.Scale(dst, dst.Bounds(), im, im.Bounds(), draw.Over, nil)
		for _, q := range []int{85, 70, 55, 40, 25} {
			var buf bytes.Buffer
			if jpeg.Encode(&buf, dst, &jpeg.Options{Quality: q}) == nil && buf.Len() <= 300<<10 {
				return buf.Bytes(), nil
			}
		}
		if w <= 128 || h <= 128 {
			return nil, errors.New("图片无法压缩至预算")
		}
		w = max(1, w*3/4)
		h = max(1, h*3/4)
	}
}
func (a *App) images(ctx context.Context, c Candidate, cfg Config) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range c.Images {
		if len(out) >= 2 {
			break
		}
		if seen[raw] {
			continue
		}
		seen[raw] = true
		var b []byte
		e := a.Registry.WithSlot(ctx, func(sub context.Context) error {
			var err error
			b, err = get(sub, a.webFor(cfg, raw, c.Overseas || overseas(c.URL)), raw, 4<<20, nil, false)
			return err
		})
		if e != nil {
			continue
		}
		b, e = CompressImage(b)
		if e == nil {
			out = append(out, "base64://"+base64.StdEncoding.EncodeToString(b))
		}
	}
	return out
}
func ValidatePush(p external.PushRequest) error {
	count := 0
	for _, n := range p.Nodes {
		for _, img := range n.Images {
			count++
			if strings.HasPrefix(img, "base64://") {
				b, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(img, "base64://"))
				if e != nil || len(b) > 2<<20 {
					return errors.New("单图超出推送限制")
				}
			} else if !ValidURL(img) {
				return errors.New("图片地址无效")
			}
		}
	}
	if count > 15 {
		return errors.New("图片数量超过 15")
	}
	if bytes.Contains(bytes.ToLower(p.Summary), []byte("base64://")) || bytes.Contains(bytes.ToLower(p.Summary), []byte("data:image/")) {
		return errors.New("归档包含内嵌图片")
	}
	b, e := json.Marshal(p)
	if e != nil || len(b) > 16<<20 {
		return errors.New("推送载荷超过 16 MiB")
	}
	return nil
}
func (a *App) Generate(ctx context.Context, cfg Config, key, kind string) (external.PushRequest, []string, error) {
	p := external.PushRequest{IdempotencyKey: key, TriggerKind: kind, Title: time.Now().In(Beijing).Format("01月02日") + " 资讯简报"}
	items := a.collect(ctx, cfg)
	if len(items) == 0 {
		return p, nil, errors.New("没有可用候选")
	}
	secs := Sections(cfg, a.Pool, a.Hot)
	var events []Event
	var e error
	if a.Hot {
		events, e = a.model(ctx, cfg, "select", items)
		if e != nil {
			return p, nil, e
		}
		events = grounded(events, items, secs, a.Hot, cfg.MaxItems)
		ids := map[int]bool{}
		for _, ev := range events {
			for _, id := range ev.CandidateIDs {
				ids[id] = true
			}
		}
		selected := []Candidate{}
		for _, it := range items {
			if ids[it.ID] {
				selected = append(selected, it)
			}
		}
		parallel(ctx, len(selected), func(i int) { selected[i] = a.article(ctx, selected[i], cfg) })
		items = selected
		events = nil
		for _, sec := range secs {
			group := []Candidate{}
			for _, it := range items {
				if it.Section == sec.Name {
					group = append(group, it)
				}
			}
			if len(group) == 0 {
				continue
			}
			ev, er := a.model(ctx, cfg, "summarize", group)
			if er != nil {
				a.Log.Warn("跳过总结失败板块")
				continue
			}
			events = append(events, ev...)
		}
	} else {
		if cfg.FetchArticle || cfg.EnableImages {
			parallel(ctx, len(items), func(i int) {
				if cfg.FetchArticle || len(items[i].Images) == 0 {
					items[i] = a.article(ctx, items[i], cfg)
				}
			})
		}
		events, e = a.summarizeBatches(ctx, cfg, items)
		if e != nil {
			return p, nil, e
		}
	}
	events = grounded(events, items, secs, a.Hot, cfg.MaxItems)
	if !a.Hot {
		events = organizeEvents(events)
	}
	if len(events) == 0 {
		return p, nil, errors.New("模型未返回有效选题")
	}
	byID := map[int]Candidate{}
	for _, it := range items {
		byID[it.ID] = it
	}
	sections := []string{}
	groups := map[string][]Event{}
	for _, ev := range events {
		if _, ok := groups[ev.Section]; !ok {
			sections = append(sections, ev.Section)
		}
		groups[ev.Section] = append(groups[ev.Section], ev)
	}
	nodeName := p.Title
	p.Nodes = append(p.Nodes, external.Node{Name: nodeName, Text: "📋 概览"})
	ordered := make([]Event, 0, len(events))
	var fallback strings.Builder
	fallback.WriteString("📋 概览\n\n")
	for _, sec := range sections {
		lines := []string{"【" + sec + "】"}
		for _, ev := range groups[sec] {
			ordered = append(ordered, ev)
			lines = append(lines, fmt.Sprintf("#%d %s", len(ordered), ev.Title))
		}
		block := strings.Join(lines, "\n")
		p.Nodes = append(p.Nodes, external.Node{Name: nodeName, Text: block})
		fallback.WriteString(block + "\n\n")
	}
	archive := []OutputItem{}
	fps := []string{}
	imageCount := 0
	for i, ev := range ordered {
		cs := []Candidate{}
		for _, id := range ev.CandidateIDs {
			cs = append(cs, byID[id])
		}
		sort.SliceStable(cs, func(i, j int) bool { return cs[i].FirstParty && !cs[j].FirstParty })
		links := []string{}
		sources := []string{}
		seen := map[string]bool{}
		imgs := []string{}
		for _, c := range cs {
			u := CanonicalURL(c.URL)
			if !seen[u] {
				links = append(links, u)
				src := Clip(c.Source, 100)
				if src == "" {
					src = "原文"
				}
				sources = append(sources, src+"："+u)
				seen[u] = true
			}
			fps = append(fps, Fingerprints(c)...)
			if cfg.EnableImages && imageCount < cfg.MaxImages && len(imgs) < 2 {
				images := a.images(ctx, c, cfg)
				n := min(len(images), min(2-len(imgs), cfg.MaxImages-imageCount))
				imgs = append(imgs, images[:n]...)
				imageCount += n
			}
		}
		parts := []string{fmt.Sprintf("#%d 【%s】%s", i+1, ev.Section, ev.Title)}
		if ev.Lead != "" {
			parts = append(parts, ev.Lead)
		}
		if ev.Details != "" {
			parts = append(parts, ev.Details)
		}
		if len(sources) > 0 {
			parts = append(parts, "来源：\n"+strings.Join(sources, "\n"))
		}
		text := strings.Join(parts, "\n\n")
		p.Nodes = append(p.Nodes, external.Node{Name: nodeName, Text: text, Images: imgs})
		archive = append(archive, OutputItem{ev.Section, ev.Title, ev.Lead, ev.Details, links})
		fallback.WriteString(fmt.Sprintf("#%d 【%s】%s\n", i+1, ev.Section, ev.Title))
		if ev.Lead != "" {
			fallback.WriteString(ev.Lead + "\n")
		}
		if len(sources) > 0 {
			fallback.WriteString(strings.Join(sources, "\n") + "\n")
		}
		fallback.WriteString("\n")
	}
	p.FallbackText = fallback.String()
	p.ItemCount = len(archive)
	p.Summary, _ = json.Marshal(map[string]any{"title": p.Title, "items": archive})
	return p, fps, ValidatePush(p)
}
func Preview(dir string, p external.PushRequest) error {
	if e := os.MkdirAll(dir, 0700); e != nil {
		return errors.New("预览目录创建失败")
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	if os.WriteFile(filepath.Join(dir, "briefing.json"), b, 0600) != nil {
		return errors.New("预览保存失败")
	}
	var md strings.Builder
	md.WriteString("# " + p.Title + "\n\n")
	n := 0
	for _, node := range p.Nodes {
		md.WriteString("## " + node.Name + "\n\n" + node.Text + "\n\n")
		for _, img := range node.Images {
			if strings.HasPrefix(img, "base64://") {
				b, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(img, "base64://"))
				if e == nil {
					n++
					name := fmt.Sprintf("image-%02d.jpg", n)
					if os.WriteFile(filepath.Join(dir, name), b, 0600) != nil {
						return errors.New("预览保存失败")
					}
					fmt.Fprintf(&md, "![图片](%s)\n\n", name)
				}
			}
		}
	}
	if os.WriteFile(filepath.Join(dir, "briefing.md"), []byte(md.String()), 0600) != nil {
		return errors.New("预览保存失败")
	}
	return nil
}
