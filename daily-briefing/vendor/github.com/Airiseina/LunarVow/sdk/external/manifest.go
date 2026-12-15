// Package external implements the LunarVow external plugin protocol using only the standard library.
package external

import (
	"encoding/json"
	"time"
)

const (
	CapPushForward  = "push_forward"
	CapLifeFeed     = "life_feed"
	CapProfileWrite = "profile_write"
	CapChatTool     = "chat_tool"
	CapPullRead     = "pull_read"
	CapLLMDigest    = "llm_digest"
)

// PullRequest asks an HTTP plugin for raw public material, without plugin-side LLM work.
type PullRequest struct {
	Topic        string   `json:"topic,omitempty"`
	Keywords     []string `json:"keywords,omitempty"`
	Limit        int      `json:"limit,omitempty"`
	FetchArticle bool     `json:"fetch_article,omitempty"`
}
type PullItem struct {
	IdempotencyKey string     `json:"idempotency_key"`
	Kind           string     `json:"kind"`
	Title          string     `json:"title"`
	URL            string     `json:"url"`
	Source         string     `json:"source"`
	Section        string     `json:"section"`
	Text           string     `json:"text"`
	Images         []string   `json:"images"`
	PublishedAt    *time.Time `json:"published_at,omitempty"`
}
type PullResponse struct {
	Items   []PullItem `json:"items"`
	Summary string     `json:"summary"`
}

type Field struct {
	Type     string           `json:"type"`
	Title    string           `json:"title,omitempty"`
	Hint     string           `json:"hint,omitempty"`
	Default  any              `json:"default,omitempty"`
	Options  []any            `json:"options,omitempty"`
	Min      *float64         `json:"min,omitempty"`
	Max      *float64         `json:"max,omitempty"`
	Items    map[string]Field `json:"items,omitempty"`
	ItemType string           `json:"item_type,omitempty"`
	Special  string           `json:"special,omitempty"`
	Order    *int             `json:"order,omitempty"`
	Group    string           `json:"group,omitempty"`
}
type Builder struct {
	Key   string
	Field Field
}

func String(key string) Builder { return Builder{key, Field{Type: "string"}} }
func Text(key string) Builder   { return Builder{key, Field{Type: "text"}} }
func Int(key string) Builder    { return Builder{key, Field{Type: "int"}} }
func Float(key string) Builder  { return Builder{key, Field{Type: "float"}} }
func Bool(key string) Builder   { return Builder{key, Field{Type: "bool"}} }
func Time(key string) Builder   { return Builder{key, Field{Type: "time"}} }
func Select(key string) Builder { return Builder{key, Field{Type: "select"}} }
func Secret(key string) Builder { return Builder{key, Field{Type: "secret"}} }
func List(key, itemType string) Builder {
	return Builder{key, Field{Type: "list", ItemType: itemType}}
}
func Object(key string, fields ...Builder) Builder {
	return Builder{key, Field{Type: "object", Items: Schema(fields...)}}
}
func (b Builder) Title(v string) Builder          { b.Field.Title = v; return b }
func (b Builder) Hint(v string) Builder           { b.Field.Hint = v; return b }
func (b Builder) Default(v any) Builder           { b.Field.Default = v; return b }
func (b Builder) Order(v int) Builder             { b.Field.Order = &v; return b }
func (b Builder) Group(v string) Builder          { b.Field.Group = v; return b }
func (b Builder) Min(v float64) Builder           { b.Field.Min = &v; return b }
func (b Builder) Max(v float64) Builder           { b.Field.Max = &v; return b }
func (b Builder) Options(values ...any) Builder   { b.Field.Options = values; return b }
func (b Builder) Items(fields ...Builder) Builder { b.Field.Items = Schema(fields...); return b }
func (b Builder) Special(v string) Builder        { b.Field.Special = v; return b }
func Schema(fields ...Builder) map[string]Field {
	m := map[string]Field{}
	for _, b := range fields {
		m[b.Key] = b.Field
	}
	return m
}

type Action struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}
type Manifest struct {
	ChatTriggers []ChatTrigger    `json:"chat_triggers,omitempty"`
	PluginID     string           `json:"plugin_id"`
	Name         string           `json:"name"`
	Version      string           `json:"version"`
	Description  string           `json:"description"`
	Capabilities []string         `json:"capabilities"`
	Fulfills     []string         `json:"fulfills,omitempty"`
	ConfigSchema map[string]Field `json:"config_schema,omitempty"`
	Actions      []Action         `json:"actions,omitempty"`
	RepoURL      string           `json:"repo_url,omitempty"`
	Mode         string           `json:"mode,omitempty"`
	EndpointURL  string           `json:"endpoint_url,omitempty"`
}
type Command struct {
	ID         int64           `json:"id"`
	ActionID   string          `json:"action_id"`
	Payload    json.RawMessage `json:"payload"`
	State      string          `json:"state"`
	Result     string          `json:"result"`
	CreatedAt  time.Time       `json:"created_at"`
	FinishedAt *time.Time      `json:"finished_at"`
}
type Sync struct {
	PluginID            string         `json:"plugin_id"`
	Enabled             bool           `json:"enabled"`
	ConfigVersion       int64          `json:"config_version"`
	ConfigValues        map[string]any `json:"config_values"`
	GrantedCapabilities []string       `json:"granted_capabilities"`
	PendingCommands     []Command      `json:"pending_commands"`
}
type Heartbeat struct {
	PluginID   string    `json:"plugin_id,omitempty"`
	Status     string    `json:"status,omitempty"`
	Summary    string    `json:"summary,omitempty"`
	RecentLogs *[]string `json:"recent_logs,omitempty"`
}
type Node struct {
	Name   string   `json:"name"`
	Text   string   `json:"text"`
	Images []string `json:"images"`
}
type PushRequest struct {
	IdempotencyKey string          `json:"idempotency_key"`
	TriggerKind    string          `json:"trigger_kind"`
	Title          string          `json:"title"`
	ItemCount      int             `json:"item_count"`
	Nodes          []Node          `json:"nodes"`
	FallbackText   string          `json:"fallback_text"`
	Summary        json.RawMessage `json:"summary_json,omitempty"`
}
type Delivery struct {
	Kind         string `json:"kind"`
	TargetID     string `json:"target_id"`
	State        string `json:"state"`
	Code         string `json:"code"`
	Receipt      string `json:"receipt"`
	FallbackUsed bool   `json:"fallback_used"`
}
type PushResult struct {
	RunID     int64      `json:"run_id"`
	State     string     `json:"state"`
	Duplicate bool       `json:"duplicate"`
	Report    []Delivery `json:"delivery_report"`
}
type Run struct {
	TriggerKind    string          `json:"trigger_kind"`
	IdempotencyKey string          `json:"idempotency_key"`
	ItemCount      int             `json:"item_count"`
	CreatedAt      time.Time       `json:"created_at"`
	FinishedAt     *time.Time      `json:"finished_at"`
	ID             int64           `json:"id"`
	State          string          `json:"state"`
	Title          string          `json:"title"`
	Summary        json.RawMessage `json:"summary_json"`
	Report         []Delivery      `json:"delivery_report"`
	Error          string          `json:"error"`
}
type LifeFeed struct {
	IdempotencyKey string         `json:"idempotency_key"`
	Kind           string         `json:"kind"`
	Title          string         `json:"title"`
	URL            string         `json:"url"`
	OccurredAt     *time.Time     `json:"occurred_at,omitempty"`
	Text           string         `json:"text"`
	Meta           map[string]any `json:"meta,omitempty"`
	Images         []string       `json:"images,omitempty"`
	TriggerEvent   bool           `json:"trigger_event"`
}
type FeedResult struct {
	FeedID    int64 `json:"feed_id"`
	Duplicate bool  `json:"duplicate"`
}

// ProfileAction submits native NapCat parameters to the cloud execution queue.
type ProfileAction struct {
	DedupKey string         `json:"dedup_key,omitempty"`
	Action   string         `json:"action"`
	Params   map[string]any `json:"params"`
}

// ChatTrigger declares a deterministic command, without model routing.
type ChatTrigger struct {
	ID           string   `json:"id"`
	Aliases      []string `json:"aliases"`
	RequireImage bool     `json:"require_image,omitempty"`
	AllowGroup   bool     `json:"allow_group,omitempty"`
	AllowDM      bool     `json:"allow_dm,omitempty"`
	Description  string   `json:"description,omitempty"`
}
type ChatToolRequest struct {
	CommandID   string `json:"command_id"`
	TriggerID   string `json:"trigger_id"`
	Scope       string `json:"scope"`
	UserKey     string `json:"user_key"`
	Text        string `json:"text"`
	ImageBase64 string `json:"image_base64,omitempty"`
	ImageMIME   string `json:"image_mime,omitempty"`
	ImageURL    string `json:"image_url,omitempty"`
}
type ChatToolResponse struct {
	ReplyText   string `json:"reply_text"`
	QuoteOrigin bool   `json:"quote_origin,omitempty"`
	Error       string `json:"error,omitempty"`
}

// DigestRequest supplies a stateless prompt to the host digest model.
type DigestRequest struct {
	System     string `json:"system"`
	User       string `json:"user"`
	MaxTokens  int    `json:"max_tokens,omitempty"`
	JSONObject bool   `json:"json_object,omitempty"`
	Operation  string `json:"operation,omitempty"`
}
type DigestResponse struct {
	Text string `json:"text"`
}
