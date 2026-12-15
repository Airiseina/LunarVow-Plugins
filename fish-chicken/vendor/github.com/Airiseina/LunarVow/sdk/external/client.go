package external

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message) }

type Client struct {
	base, id, token string
	http            *http.Client
	mu              sync.RWMutex
	sync            Sync
}
type Option func(*Client)

func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.http = h } }
func New(baseURL, pluginID, token string, opts ...Option) *Client {
	c := &Client{base: baseURL, id: pluginID, token: token, http: &http.Client{}}
	for _, o := range opts {
		o(c)
	}
	return c
}
func (c *Client) request(ctx context.Context, method, path string, in, out any, timeout time.Duration) error {
	u, err := url.Parse(c.base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return fmt.Errorf("base URL must be HTTP(S) without embedded credentials")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/plugins/v1/" + path
	var raw []byte
	if in != nil {
		raw, err = json.Marshal(in)
		if err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+c.token)
	r.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var v struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &v)
		return &APIError{res.StatusCode, v.Error}
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}
func (c *Client) remember(v Sync) {
	c.mu.Lock()
	v.GrantedCapabilities = append([]string{}, v.GrantedCapabilities...)
	c.sync = v
	c.mu.Unlock()
}
func (c *Client) HasCapability(cap string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, v := range c.sync.GrantedCapabilities {
		if v == cap {
			return true
		}
	}
	return false
}
func (c *Client) Register(ctx context.Context, m Manifest) (v Sync, e error) {
	e = c.request(ctx, "POST", "register", m, &v, 20*time.Second)
	if e == nil {
		c.remember(v)
	}
	return
}
func (c *Client) Heartbeat(ctx context.Context, h Heartbeat) (v Sync, e error) {
	if h.PluginID == "" {
		h.PluginID = c.id
	}
	e = c.request(ctx, "POST", "heartbeat", h, &v, 20*time.Second)
	if e == nil {
		c.remember(v)
	}
	return
}
func (c *Client) FinishCommand(ctx context.Context, id int64, state, result string) error {
	return c.request(ctx, "POST", fmt.Sprintf("commands/%d/finish", id), map[string]string{"state": state, "result": result}, nil, 20*time.Second)
}
func (c *Client) Push(ctx context.Context, p PushRequest) (v PushResult, e error) {
	e = c.request(ctx, "POST", "push", p, &v, 60*time.Second)
	return
}
func (c *Client) Runs(ctx context.Context) (v []Run, e error) {
	var out struct {
		Runs []Run `json:"runs"`
	}
	e = c.request(ctx, "GET", "runs", nil, &out, 20*time.Second)
	return out.Runs, e
}
func (c *Client) ReportLifeFeed(ctx context.Context, f LifeFeed) (v FeedResult, e error) {
	e = c.request(ctx, "POST", "life-feed", f, &v, 20*time.Second)
	return
}
func (c *Client) RequestProfileAction(ctx context.Context, a ProfileAction) (v json.RawMessage, e error) {
	e = c.request(ctx, "POST", "profile-actions", a, &v, 20*time.Second)
	return
}

func (c *Client) Digest(ctx context.Context, req DigestRequest) (v DigestResponse, e error) {
	e = c.request(ctx, "POST", "digest", req, &v, 185*time.Second)
	return
}
