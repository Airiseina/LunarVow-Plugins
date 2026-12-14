package engines

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const MaxImage = 5 << 20
const maxResponse = 2 << 20

type Candidate struct {
	Engine               string   `json:"engine"`
	Name                 string   `json:"name,omitempty"`
	Title                string   `json:"title,omitempty"`
	URL                  string   `json:"url,omitempty"`
	AuthorURL            string   `json:"author_url,omitempty"`
	Related              []string `json:"related,omitempty"`
	Similarity           float64  `json:"similarity"`
	Exact                bool     `json:"exact,omitempty"`
	IsArtworkSite        bool     `json:"artwork,omitempty"`
	ExcludeFromConsensus bool     `json:"exclude_consensus,omitempty"`
}
type Result struct {
	Candidates []Candidate
	Degraded   bool
	Note       string
}
type Request struct {
	Image    []byte
	ImageURL string
}
type Options struct {
	ProxyURL, SauceKey, LensKey, LensProvider string
	TempUpload                                bool
	TraceMin                                  float64
}
type Endpoints struct{ SauceNAO, TraceMoe, IQDB, SerpAPI, SearchAPI, Upload string }

func DefaultEndpoints() Endpoints {
	return Endpoints{"https://saucenao.com/search.php", "https://api.trace.moe/search?anilistInfo", "https://iqdb.org/", "https://serpapi.com/search.json", "https://www.searchapi.io/api/v1/search", "https://litterbox.catbox.moe/resources/internals/api.php"}
}
func NewClient(proxy string, timeout time.Duration) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.MaxIdleConns = 4
	transport.MaxIdleConnsPerHost = 1
	transport.IdleConnTimeout = 30 * time.Second
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil || u.Hostname() == "" || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("代理地址无效")
		}
		switch u.Scheme {
		case "http", "https", "socks5":
		case "socks5h":
			u.Scheme = "socks5"
		default:
			return nil, errors.New("代理协议无效")
		}
		transport.Proxy = http.ProxyURL(u)
	}
	return &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(r *http.Request, via []*http.Request) error { return errors.New("不允许接口重定向") }}, nil
}

type Service struct {
	Endpoints Endpoints
	Timeout   time.Duration
}

func NewService() *Service { return &Service{DefaultEndpoints(), 20 * time.Second} }
func (s *Service) client(o Options, d time.Duration) (*http.Client, error) {
	if d == 0 {
		d = s.Timeout
	}
	return NewClient(o.ProxyURL, d)
}
func degraded(note string) Result { return Result{Degraded: true, Note: note} }
func multipartRequest(ctx context.Context, endpoint, field string, image []byte, values map[string]string) (*http.Request, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for k, v := range values {
		if err := w.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	f, err := w.CreateFormFile(field, "image.jpg")
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(image); err != nil {
		return nil, err
	}
	if err = w.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err == nil {
		req.Header.Set("Content-Type", w.FormDataContentType())
	}
	return req, err
}
func read(c *http.Client, req *http.Request) ([]byte, error) {
	response, err := c.Do(req)
	if err != nil {
		return nil, errors.New("网络失败或请求超时")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("接口 HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return nil, errors.New("接口响应过大或读取失败")
	}
	return raw, nil
}
func jsonRead(c *http.Client, req *http.Request, v any) error {
	raw, err := read(c, req)
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, v) != nil {
		return errors.New("接口返回格式无效")
	}
	return nil
}
func text(v any) string {
	switch x := v.(type) {
	case string:
		return string([]rune(x)[:min(len([]rune(x)), 240)])
	case float64:
		return fmt.Sprint(x)
	case []any:
		parts := []string{}
		for _, item := range x[:min(len(x), 4)] {
			if value, ok := item.(string); ok {
				parts = append(parts, text(value))
			}
		}
		return text(strings.Join(parts, " / "))
	}
	return ""
}
func similarity(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}
func (s *Service) Search(ctx context.Context, name string, req Request, o Options) Result {
	switch name {
	case "saucenao":
		return s.SauceNAO(ctx, req, o)
	case "tracemoe":
		return s.TraceMoe(ctx, req, o)
	case "iqdb":
		return s.IQDBSearch(ctx, req, o)
	case "lens_api":
		return s.Lens(ctx, req, o)
	}
	return degraded("未知引擎")
}

// Connectivity deliberately sends no keys or pictures. Any HTTP response proves
// transport reachability; authentication and successful recognition are separate.
func (s *Service) Connectivity(ctx context.Context, names []string, o Options) string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	lines := []string{}
	for _, name := range names {
		endpoint := ""
		switch name {
		case "saucenao":
			endpoint = s.Endpoints.SauceNAO
		case "tracemoe":
			endpoint = s.Endpoints.TraceMoe
		case "iqdb":
			endpoint = s.Endpoints.IQDB
		case "lens_api":
			endpoint = s.Endpoints.SerpAPI
			if o.LensProvider == "searchapi" {
				endpoint = s.Endpoints.SearchAPI
			}
		}
		if endpoint == "" {
			continue
		}
		c, err := s.client(o, 5*time.Second)
		if err != nil {
			lines = append(lines, name+"：代理配置无效")
			continue
		}
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		req, err := http.NewRequestWithContext(ctx, "HEAD", endpoint, nil)
		if err != nil {
			lines = append(lines, name+"：地址无效")
			continue
		}
		resp, err := c.Do(req)
		if err != nil {
			lines = append(lines, name+"：网络失败或超时")
		} else {
			resp.Body.Close()
			lines = append(lines, fmt.Sprintf("%s：网络可达（HTTP %d）", name, resp.StatusCode))
		}
		c.CloseIdleConnections()
	}
	if len(lines) == 0 {
		return "未启用识图引擎"
	}
	return strings.Join(lines, "\n") + "\n仅检测网络连通性，未调用付费识图接口"
}

// FetchImage accepts only public HTTPS destinations; redirects are disabled.
func FetchImage(ctx context.Context, address string, o Options) ([]byte, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return nil, errors.New("需要原图或有效 HTTPS 图片地址")
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
	if err != nil || len(ips) == 0 {
		return nil, errors.New("图片地址无法解析")
	}
	for _, ip := range ips {
		if !ip.IP.IsGlobalUnicast() || ip.IP.IsPrivate() || ip.IP.IsLoopback() || ip.IP.IsLinkLocalUnicast() {
			return nil, errors.New("图片地址须为公网地址")
		}
	}
	c, err := NewClient(o.ProxyURL, 15*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.CloseIdleConnections()
	// Pin DNS when connecting directly to prevent rebinding between validation and dial.
	if o.ProxyURL == "" {
		tr := c.Transport.(*http.Transport)
		tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, errors.New("图片地址无效")
			}
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		}
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	resp, err := c.Do(req)
	if err != nil {
		return nil, errors.New("图片下载失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("图片下载被拒绝")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxImage+1))
	if err != nil || len(raw) > MaxImage {
		return nil, errors.New("图片超过 5 MiB 或下载失败")
	}
	return raw, nil
}
