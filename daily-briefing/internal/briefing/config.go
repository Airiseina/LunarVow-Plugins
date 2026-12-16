// Package briefing implements the independent, clean-room LunarVow briefing producers.
package briefing

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	external "github.com/Airiseina/LunarVow/sdk/external"
	builtin "github.com/Airiseina/local-plugins/daily-briefing/sources"
	"gopkg.in/yaml.v3"
)

// Version is the default release version; packaging may override it with -ldflags -X.
var Version = "3.3.1"

const Description = "插件自身采集公开资讯，通过宿主 llm_digest 复用面板模型完成编辑总结，并通过 push_forward 推送 QQ 图文转发卡片"

var Beijing = time.FixedZone("CST", 8*3600)
var clockPattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

type Source struct {
	Name        string `json:"name" yaml:"name"`
	Kind        string `json:"kind" yaml:"kind"`
	URL         string `json:"url" yaml:"url"`
	Platform    string `json:"platform" yaml:"platform"`
	Topic       string `json:"topic" yaml:"topic"`
	Enabled     *bool  `json:"enabled,omitempty" yaml:"enabled"`
	FirstParty  bool   `json:"first_party" yaml:"first_party"`
	MaxAgeHours int    `json:"max_age_hours" yaml:"max_age_hours"`
	IsX         bool   `json:"is_x" yaml:"is_x"`
}
type Section struct {
	Name        string   `json:"name" yaml:"name"`
	Priority    int      `json:"priority" yaml:"priority"`
	MaxItems    int      `json:"max_items" yaml:"max_items"`
	Keywords    []string `json:"-" yaml:"keywords"`
	KeywordRule string   `json:"keywords" yaml:"-"`
	Enabled     *bool    `json:"enabled,omitempty" yaml:"enabled"`
	Sources     []Source `json:"-" yaml:"sources"`
}
type Pool struct {
	Settings struct {
		MaxCandidates  int `yaml:"max_candidates"`
		PerSourceLimit int `yaml:"per_source_limit"`
	} `yaml:"settings"`
	Sections []Section `yaml:"sections"`
}
type Config struct {
	Tech                []string `json:"tech"`
	China               []string `json:"china"`
	Finance             []string `json:"finance"`
	Media               []string `json:"media"`
	World               []string `json:"world"`
	Optional            []string `json:"optional"`
	EnableOfficialAIRSS bool     `json:"enable_official_ai_rss"`
	CustomSources       []Source `json:"custom_sources"`
	HTTPProxy           string   `json:"http_proxy"`
	OverseasProxy       string   `json:"overseas_proxy"`
	NoProxy             string   `json:"no_proxy"`
	SearchProvider      string   `json:"search_provider"`
	SearchAPIURL        string   `json:"search_api_url"`
	SearchAPIKey        string   `json:"search_api_key"`
	ProductHuntToken    string   `json:"producthunt_token"`
	WeiboCookie         string   `json:"weibo_cookie"`
	XEnabled            bool     `json:"x_enabled"`
	XProxy              string   `json:"x_proxy"`
	XAuthToken          string   `json:"x_auth_token"`
	XCT0                string   `json:"x_ct0"`
	XLists              []string `json:"x_lists"`
	XUsers              []string `json:"x_users"`

	ScheduleTimes  []string        `json:"schedule_times"`
	Topics         json.RawMessage `json:"topics"`
	MaxItems       int             `json:"max_items"`
	Sources        []Source        `json:"sources"`
	FetchArticle   bool            `json:"fetch_article"`
	LLMModel       string          `json:"llm_model"`
	LLMAPIKey      string          `json:"llm_api_key"`
	EnableImages   bool            `json:"enable_images"`
	MaxImages      int             `json:"max_images"`
	EnableXSources bool            `json:"enable_x_sources"`
	ExtraRSSURLs   []string        `json:"extra_rss_urls"`
}

func Defaults(hot bool) Config {
	c := Config{ScheduleTimes: []string{"08:30"}, Topics: json.RawMessage(`["AI 进展","科技热点","游戏资讯"]`), MaxItems: 10, FetchArticle: true, MaxImages: 15, EnableImages: true, EnableXSources: true,
		Tech: []string{"ithome", "36kr-quick", "github-trending-today", "hackernews"}, China: []string{"zhihu"}, Finance: []string{"cls-hot"}, Media: []string{"bilibili-hot-video"}, World: []string{}, Optional: []string{}, CustomSources: []Source{}, SearchProvider: "brave"}
	if hot {
		c.ScheduleTimes = []string{"08:30", "21:15"}
		if s := os.Getenv("BRIEFING_SCHEDULE"); s != "" {
			c.ScheduleTimes = strings.Split(s, ",")
		}
		c.Topics = json.RawMessage(`[]`)
	}
	return c
}
func ValidURLProxy(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "socks5" || u.Scheme == "socks5h")
}
func ValidURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil
}
func DecodeConfig(prev Config, values map[string]any, hot bool) (Config, error) {
	if values == nil {
		return prev, nil
	}
	normalized := make(map[string]any, len(values))
	for k, v := range values {
		if v != nil {
			normalized[k] = v
			continue
		}
		switch k {
		case "llm_model", "llm_api_key", "http_proxy", "overseas_proxy", "no_proxy", "search_api_url", "search_api_key", "producthunt_token", "weibo_cookie", "x_proxy", "x_auth_token", "x_ct0":
			normalized[k] = ""
		case "topics", "sources", "extra_rss_urls", "custom_sources", "tech", "china", "finance", "media", "world", "optional", "x_lists", "x_users":
			normalized[k] = []any{}
			// Null required/ranged fields retain the previous value and still pass validation below.
		}
	}
	b, e := json.Marshal(prev)
	if e != nil {
		return prev, errors.New("配置编码失败")
	}
	var c Config
	_ = json.Unmarshal(b, &c)
	b, e = json.Marshal(normalized)
	if e != nil {
		return prev, errors.New("配置编码失败")
	}
	if json.Unmarshal(b, &c) != nil {
		return prev, errors.New("配置字段类型错误")
	}
	if len(c.ScheduleTimes) < 1 || len(c.ScheduleTimes) > 3 {
		return prev, errors.New("推送时间需要 1 至 3 个")
	}
	seen := map[string]bool{}
	for _, s := range c.ScheduleTimes {
		if !clockPattern.MatchString(s) || seen[s] {
			return prev, errors.New("推送时间必须为不重复的 HH:MM")
		}
		seen[s] = true
	}
	if c.MaxItems < 3 || c.MaxItems > 30 {
		return prev, errors.New("总条数须为 3 至 30")
	}
	if c.MaxImages < 0 || c.MaxImages > 15 {
		return prev, errors.New("图片预算须为 0 至 15")
	}
	if hot {
		var topics []Section
		if json.Unmarshal(c.Topics, &topics) != nil {
			return prev, errors.New("板块配置类型错误")
		}
		for _, s := range topics {
			if strings.TrimSpace(s.Name) == "" || s.MaxItems < 1 || s.MaxItems > 10 {
				return prev, errors.New("板块需要名称及 1 至 10 条上限")
			}
		}
	} else {
		var topics []string
		if json.Unmarshal(c.Topics, &topics) != nil {
			return prev, errors.New("主题必须为字符串列表")
		}
	}
	for _, s := range c.Sources {
		if !ValidURL(s.URL) || (s.Kind != "rss" && s.Kind != "hot_json") {
			return prev, errors.New("信源需要有效 HTTP 地址与 rss/hot_json 类型")
		}
	}
	for _, s := range c.ExtraRSSURLs {
		if !ValidURL(s) {
			return prev, errors.New("额外 RSS 地址无效")
		}
	}

	for group, ids := range map[string][]string{"tech": c.Tech, "china": c.China, "finance": c.Finance, "media": c.Media, "world": c.World, "optional": c.Optional} {
		seen := map[string]bool{}
		for _, id := range ids {
			meta, ok := builtin.Lookup(id)
			if !ok || meta.Group != group || seen[id] {
				return prev, errors.New("内置信源选择无效或重复")
			}
			seen[id] = true
		}
	}
	for _, proxy := range []string{c.HTTPProxy, c.OverseasProxy, c.XProxy} {
		if proxy != "" && !ValidURLProxy(proxy) {
			return prev, errors.New("代理需要有效 HTTP(S)/SOCKS5 地址")
		}
	}
	if c.SearchProvider != "" && c.SearchProvider != "brave" && c.SearchProvider != "openserp" {
		return prev, errors.New("搜索类型需要 brave/openserp")
	}
	if c.SearchAPIURL != "" && !ValidURL(c.SearchAPIURL) {
		return prev, errors.New("搜索地址无效")
	}
	for _, src := range c.CustomSources {
		if !ValidURL(src.URL) || (src.Kind != "rss" && src.Kind != "hot_json") {
			return prev, errors.New("自定义信源需要 HTTP 地址及 rss/hot_json 类型")
		}
	}
	return c, nil
}
func NextTime(now time.Time, times []string) time.Time {
	now = now.In(Beijing)
	var next time.Time
	for _, s := range times {
		if !clockPattern.MatchString(s) {
			continue
		}
		v, _ := time.ParseInLocation("2006-01-02 15:04", now.Format("2006-01-02")+" "+s, Beijing)
		if !v.After(now) {
			v = v.AddDate(0, 0, 1)
		}
		if next.IsZero() || v.Before(next) {
			next = v
		}
	}
	return next
}

var envPattern = regexp.MustCompile(`\$\{([A-Z_0-9]+)(?::-([^}]*))?\}`)

const DefaultSectionsPath = "config/sections.yaml"

func ReadPool(path string) (Pool, error) {
	return ReadPoolWithDefault(path, true, nil)
}

// ReadPoolWithDefault only falls back for an implicit, missing default file.
// Invalid YAML, permission errors and explicitly selected files remain errors.
func ReadPoolWithDefault(path string, explicit bool, defaultSections []byte) (Pool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if !explicit && path == DefaultSectionsPath && errors.Is(err, os.ErrNotExist) && len(defaultSections) > 0 {
			b = defaultSections
		} else {
			return Pool{}, errors.New("无法读取板块配置")
		}
	}
	return ParsePool(b)
}

// ParsePool shares validation and environment expansion for file and embedded YAML.
func ParsePool(b []byte) (Pool, error) {
	var p Pool
	b = envPattern.ReplaceAllFunc(b, func(v []byte) []byte {
		m := envPattern.FindSubmatch(v)
		s := os.Getenv(string(m[1]))
		if s == "" {
			s = string(m[2])
		}
		return []byte(s)
	})
	if yaml.Unmarshal(b, &p) != nil {
		return p, errors.New("板块 YAML 无效")
	}
	if p.Settings.MaxCandidates == 0 {
		p.Settings.MaxCandidates = 80
	}
	if p.Settings.PerSourceLimit == 0 {
		p.Settings.PerSourceLimit = 20
	}
	if p.Settings.MaxCandidates < 1 || p.Settings.MaxCandidates > 80 || p.Settings.PerSourceLimit < 1 || p.Settings.PerSourceLimit > 30 {
		return p, errors.New("候选预算范围无效")
	}
	sort.SliceStable(p.Sections, func(i, j int) bool { return p.Sections[i].Priority < p.Sections[j].Priority })
	for _, s := range p.Sections {
		if s.Name == "" || s.MaxItems < 1 || s.MaxItems > 10 {
			return p, errors.New("板块名称或条数无效")
		}
		for _, v := range s.Sources {
			if v.Kind != "rss" && v.Kind != "newsnow" && v.Kind != "trendradar_hot" {
				return p, errors.New("信源类型无效")
			}
		}
	}
	return p, nil
}
func active(v *bool) bool { return v == nil || *v }
func Sections(c Config, p Pool, hot bool) []Section {
	if !hot {
		return []Section{{Name: "资讯", MaxItems: c.MaxItems, Sources: c.Sources}}
	}
	list := p.Sections
	var custom []Section
	_ = json.Unmarshal(c.Topics, &custom)
	if len(custom) > 0 {
		var all []Source
		for _, s := range list {
			all = append(all, s.Sources...)
		}
		for i := range custom {
			custom[i].Sources = all
			custom[i].Keywords = strings.FieldsFunc(custom[i].KeywordRule, func(r rune) bool { return r == ',' || r == '，' })
			for _, s := range list {
				if s.Name == custom[i].Name {
					custom[i].Sources = s.Sources
					break
				}
			}
		}
		list = custom
	}
	result := []Section{}
	for _, s := range list {
		if !active(s.Enabled) {
			continue
		}
		s.Sources = append([]Source{}, s.Sources...)
		for _, v := range c.ExtraRSSURLs {
			s.Sources = append(s.Sources, Source{Name: "补充RSS", URL: v, Kind: "rss"})
		}
		result = append(result, s)
	}
	return result
}
func MatchKeywords(s string, words []string) bool {
	s = strings.ToLower(s)
	hasAny, matched := false, false
	for _, line := range words {
		for _, w := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == '，' }) {
			w = strings.ToLower(strings.TrimSpace(w))
			if w == "" {
				continue
			}
			switch w[0] {
			case '+':
				if !strings.Contains(s, w[1:]) {
					return false
				}
			case '!':
				if strings.Contains(s, w[1:]) {
					return false
				}
			default:
				hasAny = true
				matched = matched || strings.Contains(s, w)
			}
		}
	}
	return !hasAny || matched
}
func Manifest(id string, c Config, hot bool) external.Manifest {
	fields := []external.Builder{
		external.List("topics", "string").Title("关注主题").Default([]string{"AI 进展", "科技热点", "游戏资讯"}).Order(1),
		external.Int("max_items").Title("单次条数上限").Min(3).Max(30).Default(10).Order(2),
		external.Bool("fetch_article").Title("抓取正文与缺失配图").Default(true).Order(3),
		external.Bool("enable_official_ai_rss").Title("官方 AI RSS 池").Default(false).Hint("OpenAI / Hugging Face / Google AI / GitHub Blog；海外代理分流").Group("RSS 与自定义信源").Order(20),
		external.List("custom_sources", "object").Title("自定义 RSS / 热榜 JSON").Items(external.String("name"), external.Select("kind").Options("rss", "hot_json").Default("rss"), external.String("url"), external.String("topic"), external.Bool("enabled").Default(true)).Default([]Source{}).Group("RSS 与自定义信源").Order(21),
		external.Secret("producthunt_token").Title("Product Hunt GraphQL Token").Hint("留空使用官方 RSS").Default("").Group("平台凭据（可选）").Order(30),
		external.Secret("weibo_cookie").Title("微博 Cookie 覆盖").Hint("留空使用公开访客 Cookie 兜底").Default("").Group("平台凭据（可选）").Order(31),
		external.String("http_proxy").Title("通用代理（HTTP/SOCKS5）").Group("网络与代理").Default("").Order(40),
		external.String("overseas_proxy").Title("海外专用代理").Hint("留空回退通用代理").Group("网络与代理").Default("").Order(41),
		external.String("no_proxy").Title("直连主机规则").Group("网络与代理").Default("").Order(42),
		external.Select("search_provider").Options("brave", "openserp").Title("搜索提供者").Default("brave").Group("可选搜索").Order(50),
		external.String("search_api_url").Title("搜索 API 地址").Hint("留空关闭搜索").Default("").Group("可选搜索").Order(51),
		external.Secret("search_api_key").Title("搜索密钥").Default("").Group("可选搜索").Order(52),
		external.List("schedule_times", "time").Title("北京时间推送时刻").Default(c.ScheduleTimes).Group("手动简报与定时").Order(70),
		external.Bool("enable_images").Title("手动简报配图").Default(true).Group("手动简报与定时").Order(71),
		external.Int("max_images").Title("手动简报图片预算").Min(0).Max(15).Default(15).Group("手动简报与定时").Order(72),
		external.String("llm_model").Title("手动总结模型覆盖").Default("").Group("手动简报与定时").Order(73),
		external.Secret("llm_api_key").Title("手动总结密钥覆盖").Default("").Group("手动简报与定时").Order(74),
	}
	defaults := map[string][]string{"tech": c.Tech, "china": c.China, "finance": c.Finance, "media": c.Media, "world": c.World, "optional": c.Optional}
	labels := map[string]string{"tech": "科技与开发", "china": "综合热榜", "finance": "财经快讯", "media": "娱乐影音与体育", "world": "国际资讯", "optional": "可选高反爬源"}
	for i, group := range []string{"tech", "china", "finance", "media", "world", "optional"} {
		opts := []any{}
		for _, m := range builtin.Catalog() {
			if m.Group == group {
				opts = append(opts, map[string]any{"value": m.ID, "label": m.Name})
			}
		}
		fields = append(fields, external.List(group, "string").Title(labels[group]).Options(opts...).Default(defaults[group]).Group("内置热榜平台").Order(10+i))
	}
	hint := "暂未启用，后续版本开放直连；当前零网络请求"
	for i, f := range []external.Builder{external.Bool("x_enabled").Title("启用 X（预留）").Default(false), external.String("x_proxy").Title("X 专用代理").Default(""), external.Secret("x_auth_token").Title("X auth_token").Default(""), external.Secret("x_ct0").Title("X ct0").Default(""), external.List("x_lists", "string").Title("X 列表").Default([]string{}), external.List("x_users", "string").Title("X 关注用户").Default([]string{})} {
		fields = append(fields, f.Group("X（预留占位）").Hint(hint).Order(60+i))
	}
	return external.Manifest{PluginID: id, Name: "每日全网资讯", Version: Version, Description: Description, Fulfills: []string{"daily_briefing"}, RepoURL: "https://github.com/Airiseina/LunarVow-Plugins", Capabilities: []string{external.CapLLMDigest, external.CapPushForward, external.CapPullRead}, ConfigSchema: external.Schema(fields...), Actions: []external.Action{{ID: "run_now", Label: "立即生成并推送简报"}, {ID: "test_sources", Label: "检测启用信源"}, {ID: "reconcile_now", Label: "核对送达"}}}
}
