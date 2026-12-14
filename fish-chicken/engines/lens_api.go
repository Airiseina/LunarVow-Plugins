package engines

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

func (s *Service) Lens(ctx context.Context, in Request, o Options) Result {
	if o.LensKey == "" {
		return degraded("Lens 未配置接口密钥")
	}
	c, err := s.client(o, 0)
	if err != nil {
		return degraded("代理配置无效")
	}
	defer c.CloseIdleConnections()
	imageURL := in.ImageURL
	if o.TempUpload {
		req, err := multipartRequest(ctx, s.Endpoints.Upload, "fileToUpload", in.Image, map[string]string{"reqtype": "fileupload", "time": "1h"})
		if err != nil {
			return degraded("临时上传请求失败")
		}
		raw, err := read(c, req)
		if err != nil {
			return degraded("临时上传失败")
		}
		imageURL = strings.TrimSpace(string(raw))
	}
	u, err := url.Parse(imageURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return degraded("Lens 需要有效 HTTPS 原图地址；可选开启一小时临时上传")
	}
	endpoint := s.Endpoints.SerpAPI
	parameter := "url"
	if o.LensProvider == "searchapi" {
		endpoint = s.Endpoints.SearchAPI
		parameter = "image_url"
	}
	u, err = url.Parse(endpoint)
	if err != nil {
		return degraded("Lens 接口地址无效")
	}
	query := u.Query()
	query.Set("engine", "google_lens")
	query.Set("api_key", o.LensKey)
	query.Set(parameter, imageURL)
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return degraded("Lens 请求失败")
	}
	type match struct {
		Title  string `json:"title"`
		Link   string `json:"link"`
		URL    string `json:"url"`
		Source string `json:"source"`
	}
	var body struct {
		Error  any     `json:"error"`
		Exact  []match `json:"exact_matches"`
		Visual []match `json:"visual_matches"`
	}
	if err = jsonRead(c, req, &body); err != nil {
		return degraded(err.Error())
	}
	if body.Error != nil {
		return degraded("Lens 接口暂不可用，请检查配额或密钥")
	}
	out := Result{}
	add := func(matches []match, exact bool) {
		for _, m := range matches[:min(len(matches), 50)] {
			link := m.Link
			if link == "" {
				link = m.URL
			}
			if len(link) > 2048 {
				continue
			}
			out.Candidates = append(out.Candidates, Candidate{Engine: "lens_api", Name: text(m.Title), Title: text(m.Title), URL: link, Exact: exact, Similarity: 1})
		}
	}
	add(body.Exact, true)
	add(body.Visual, false)
	return out
}
