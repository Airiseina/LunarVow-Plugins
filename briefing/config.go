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
	"gopkg.in/yaml.v3"
)

// Version is the default release version; packaging may override it with -ldflags -X.
var Version = "2.2.0"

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
		Sources: []Source{{Name: "OpenAI", Kind: "rss", URL: "https://openai.com/news/rss.xml"}, {Name: "Hacker News", Kind: "rss", URL: "https://hnrss.org/frontpage"}}}
	if hot {
		c.ScheduleTimes = []string{"08:30", "21:15"}
		if s := os.Getenv("BRIEFING_SCHEDULE"); s != "" {
			c.ScheduleTimes = strings.Split(s, ",")
		}
		c.Topics = json.RawMessage(`[]`)
	}
	return c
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
		case "llm_model", "llm_api_key":
			normalized[k] = ""
		case "topics", "sources", "extra_rss_urls":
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
	fields := []external.Builder{external.List("schedule_times", "time").Title("北京时间").Default(c.ScheduleTimes).Order(1), external.String("llm_model").Title("覆盖模型").Default("")}
	topicFields := external.Object("topic", external.String("name").Title("名称"), external.String("keywords").Title("关键词"), external.Int("max_items").Min(1).Max(10).Default(4), external.Bool("enabled").Default(true))
	if hot {
		fields = append(fields, external.Builder{Key: "topics", Field: external.Field{Type: "list", ItemType: "object", Items: topicFields.Field.Items, Default: []any{}}}, external.Bool("enable_images").Default(true), external.Int("max_images").Min(0).Max(15).Default(15), external.Bool("enable_x_sources").Default(true), external.List("extra_rss_urls", "string").Default([]string{}))
	} else {
		var topics []string
		_ = json.Unmarshal(c.Topics, &topics)
		fields = append(fields, external.Int("max_items").Title("总条数").Min(3).Max(30).Default(c.MaxItems).Order(3), external.Bool("fetch_article").Title("读取原文").Default(c.FetchArticle), external.List("topics", "string").Default(topics), external.List("sources", "object").Items(external.String("name"), external.Select("kind").Options("rss", "hot_json").Default("rss"), external.String("url"), external.String("topic"), external.Bool("enabled").Default(true)).Default(c.Sources))
	}
	// Optional panel secret; environment credentials are never exposed in defaults.
	fields = append(fields, external.Secret("llm_api_key").Title("模型密钥覆盖").Default(""))
	actions := []external.Action{{ID: "run_now", Label: "立即生成并推送"}, {ID: "test_sources", Label: "检测信源连通性"}}
	if hot {
		actions = append(actions, external.Action{ID: "reconcile_now", Label: "核对送达"})
	}
	return external.Manifest{PluginID: id, Name: id, Version: Version, Description: "Go 独立简报", Capabilities: []string{external.CapPushForward, external.CapPullRead}, Fulfills: []string{"daily_briefing"}, ConfigSchema: external.Schema(fields...), Actions: actions}
}
