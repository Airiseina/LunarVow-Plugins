package engines

import (
	"context"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var tablePattern = regexp.MustCompile(`(?is)<table\b[^>]*>.*?</table>`)
var hrefPattern = regexp.MustCompile(`(?is)href\s*=\s*["']([^"']+)["']`)
var percentPattern = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%`)

func (s *Service) IQDBSearch(ctx context.Context, in Request, o Options) Result {
	timeout := 15 * time.Second
	if s.Timeout > 0 && s.Timeout < timeout {
		timeout = s.Timeout
	}
	c, err := s.client(o, timeout)
	if err != nil {
		return degraded("代理配置无效")
	}
	defer c.CloseIdleConnections()
	req, err := multipartRequest(ctx, s.Endpoints.IQDB, "file", in.Image, nil)
	if err != nil {
		return degraded("无法创建请求")
	}
	raw, err := read(c, req)
	if err != nil {
		return degraded(err.Error())
	}
	out := Result{}
	for _, table := range tablePattern.FindAllString(string(raw), 50) {
		percent := percentPattern.FindStringSubmatch(table)
		if len(percent) == 0 {
			continue
		}
		sim, _ := strconv.ParseFloat(percent[1], 64)
		for _, m := range hrefPattern.FindAllStringSubmatch(table, 24) {
			u := html.UnescapeString(m[1])
			if strings.HasPrefix(u, "//") {
				u = "https:" + u
			}
			parsed, err := url.Parse(u)
			if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
				continue
			}
			out.Candidates = append(out.Candidates, Candidate{Engine: "iqdb", URL: u, Similarity: similarity(sim / 100), IsArtworkSite: true})
		}
	}
	if strings.Contains(strings.ToLower(string(raw)), "too many requests") || strings.Contains(strings.ToLower(string(raw)), "service unavailable") {
		return degraded("IQDB 暂不可用")
	}
	return out
}
