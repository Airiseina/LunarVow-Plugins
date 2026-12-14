package main

import (
	"encoding/json"
	"math"
	"sync"

	"github.com/Airiseina/LunarVow/sdk/external"
)

type Config struct {
	Engines         []string `json:"engines"`
	SearchInterval  int      `json:"search_interval_sec"`
	Cooldown        int      `json:"per_user_cooldown_sec"`
	MaxQueue        int      `json:"max_queue"`
	UserQuota       int      `json:"quota_per_user_day"`
	GlobalQuota     int      `json:"quota_global_day"`
	CacheEnabled    bool     `json:"cache_enabled"`
	CacheDays       int      `json:"cache_days"`
	CacheMax        int      `json:"cache_max"`
	MaxAccounts     int      `json:"max_accounts"`
	StrictConsensus bool     `json:"strict_consensus"`
	DropWeakPixiv   bool     `json:"drop_weak_pixiv"`
	PixivMin        float64  `json:"pixiv_min_similarity"`
	TraceMin        float64  `json:"tracemoe_min_similarity"`
	ProxyURL        string   `json:"proxy_url"`
	SauceKey        string   `json:"saucenao_api_key"`
	LensProvider    string   `json:"lens_provider"`
	LensKey         string   `json:"lens_api_key"`
	TempUpload      bool     `json:"temp_upload_enabled"`
}

func configSchema() map[string]external.Field {
	fields := []external.Builder{
		external.List("engines", "string").Title("识图引擎").Options("saucenao", "tracemoe", "iqdb", "lens_api").Default([]string{"saucenao", "tracemoe", "iqdb"}).Group("引擎").Hint("按所选引擎串行查询；Lens 需要接口密钥"),
	}
	addInt := func(key, title, group string, def, low, high int) {
		fields = append(fields, external.Int(key).Title(title).Group(group).Default(def).Min(float64(low)).Max(float64(high)).Hint("取值超出范围时自动收敛至边界"))
	}
	addInt("search_interval_sec", "全局查询间隔（秒）", "流控与配额", 20, 0, 300)
	addInt("per_user_cooldown_sec", "每用户冷却（秒）", "流控与配额", 15, 0, 600)
	addInt("max_queue", "最大等待人数", "流控与配额", 3, 1, 20)
	addInt("quota_per_user_day", "每用户日配额", "流控与配额", 25, 1, 1000)
	addInt("quota_global_day", "全局日配额", "流控与配额", 300, 1, 10000)
	fields = append(fields, external.Bool("cache_enabled").Title("启用缓存").Default(true).Group("缓存与收敛").Hint("命中缓存不进入队列、不消耗配额与冷却"))
	addInt("cache_days", "缓存有效天数", "缓存与收敛", 30, 1, 365)
	addInt("cache_max", "最大缓存条目", "缓存与收敛", 500, 10, 5000)
	addInt("max_accounts", "最多输出账号", "缓存与收敛", 3, 1, 10)
	fields = append(fields,
		external.Bool("strict_consensus").Title("严格姓名共识").Default(true).Group("缓存与收敛").Hint("优先跨引擎佐证；单引擎保留一致或多数姓名，冲突平票时隐藏；画作与动画不参与投票"),
		external.Bool("drop_weak_pixiv").Title("过滤低相似画作").Default(true).Group("缓存与收敛").Hint("过滤低于画作相似度阈值的图库结果"),
		external.Float("pixiv_min_similarity").Title("画作最低相似度").Default(0.8).Min(0).Max(1).Group("缓存与收敛").Hint("0 到 1；仅在启用低相似画作过滤时生效"),
		external.Float("tracemoe_min_similarity").Title("动画最低相似度").Default(0.88).Min(0).Max(1).Group("缓存与收敛").Hint("0 到 1；低于阈值的动画结果不输出"),
		external.String("proxy_url").Title("代理地址").Default("").Group("网络与密钥").Hint("可选代理地址（如 http://mihomo:7890）"),
		external.Secret("saucenao_api_key").Title("SauceNAO 密钥").Default("").Group("网络与密钥").Hint("建议配置免费 SauceNAO API Key 避免云服务器 IP 限频"),
		external.Select("lens_provider").Title("Lens 接口提供商").Options("serpapi", "searchapi").Default("serpapi").Group("网络与密钥").Hint("选择与 Lens 密钥对应的接口提供商"),
		external.Secret("lens_api_key").Title("Lens 接口密钥").Default("").Group("网络与密钥").Hint("SerpAPI 或 SearchAPI.io API Key（仅启用 lens_api 时使用）"),
		external.Bool("temp_upload_enabled").Title("允许临时上传原图").Default(false).Group("网络与密钥").Hint("仅在启用 lens_api 且海外接口无法直连 QQ 原图时开启：将待查图临时上传至 litterbox（1 小时后自动过期），请注意图片隐私边界"),
	)
	for i := range fields {
		fields[i] = fields[i].Order(i + 1)
	}
	return external.Schema(fields...)
}

type ConfigStore struct {
	mu    sync.RWMutex
	value Config
}

func NewConfigStore() *ConfigStore { s := &ConfigStore{}; s.Apply(nil); return s }
func (s *ConfigStore) Apply(values map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	merged := map[string]any{}
	if s.value.MaxQueue != 0 {
		raw, _ := json.Marshal(s.value)
		_ = json.Unmarshal(raw, &merged)
	}
	for key, f := range configSchema() {
		v, ok := values[key]
		if !ok {
			if _, exists := merged[key]; exists {
				continue
			}
			v = f.Default
		}
		raw, err := json.Marshal(v)
		if err != nil {
			continue
		}
		var n any
		if json.Unmarshal(raw, &n) != nil {
			continue
		}
		switch f.Type {
		case "int", "float":
			x, ok := n.(float64)
			if !ok || math.IsNaN(x) || math.IsInf(x, 0) {
				continue
			}
			x = max(*f.Min, min(*f.Max, x))
			if f.Type == "int" {
				x = math.Trunc(x)
			}
			n = x
		case "bool":
			if _, ok := n.(bool); !ok {
				continue
			}
		case "string", "secret", "select":
			if _, ok := n.(string); !ok {
				continue
			}
			if f.Type == "select" && n != "serpapi" && n != "searchapi" {
				continue
			}
		case "list":
			list, ok := n.([]any)
			if !ok {
				continue
			}
			unique := map[string]bool{}
			names := []string{}
			for _, item := range list {
				name, _ := item.(string)
				if (name == "saucenao" || name == "tracemoe" || name == "iqdb" || name == "lens_api") && !unique[name] {
					names = append(names, name)
					unique[name] = true
				}
			}
			n = names
		}
		merged[key] = n
	}
	raw, _ := json.Marshal(merged)
	_ = json.Unmarshal(raw, &s.value)
}
func (s *ConfigStore) Snapshot() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.value
	c.Engines = append([]string{}, c.Engines...)
	return c
}
