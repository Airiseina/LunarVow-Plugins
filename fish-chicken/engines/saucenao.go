package engines

import (
	"context"
	"strconv"
)

func (s *Service) SauceNAO(ctx context.Context, in Request, o Options) Result {
	c, err := s.client(o, 0)
	if err != nil {
		return degraded("代理配置无效")
	}
	defer c.CloseIdleConnections()
	values := map[string]string{"output_type": "2", "db": "999"}
	if o.SauceKey != "" {
		values["api_key"] = o.SauceKey
	}
	req, err := multipartRequest(ctx, s.Endpoints.SauceNAO, "file", in.Image, values)
	if err != nil {
		return degraded("无法创建请求")
	}
	var body struct {
		Header struct {
			Status int `json:"status"`
		} `json:"header"`
		Results []struct {
			Header struct {
				Similarity string `json:"similarity"`
			} `json:"header"`
			Data map[string]any `json:"data"`
		} `json:"results"`
	}
	if err = jsonRead(c, req, &body); err != nil {
		return degraded(err.Error())
	}
	if body.Header.Status < 0 {
		return degraded("SauceNAO 配额或接口暂不可用")
	}
	out := Result{}
	for _, r := range body.Results[:min(len(body.Results), 50)] {
		sim, _ := strconv.ParseFloat(r.Header.Similarity, 64)
		v := Candidate{Engine: "saucenao", Similarity: similarity(sim / 100), Name: text(r.Data["member_name"]), Title: text(r.Data["title"])}
		if v.Name == "" {
			v.Name = text(r.Data["author_name"])
		}
		if v.Name == "" {
			v.Name = text(r.Data["creator"])
		}
		if urls, ok := r.Data["ext_urls"].([]any); ok {
			for _, link := range urls[:min(len(urls), 8)] {
				if u, ok := link.(string); ok && len(u) <= 2048 {
					if v.URL == "" {
						v.URL = u
					} else {
						v.Related = append(v.Related, u)
					}
				}
			}
		}
		if id := text(r.Data["member_id"]); id != "" {
			v.AuthorURL = "https://www.pixiv.net/users/" + id
		}
		if handle := text(r.Data["twitter_user_handle"]); handle != "" {
			v.AuthorURL = "https://x.com/" + handle
		}
		if u := text(r.Data["author_url"]); u != "" {
			v.AuthorURL = u
		}
		out.Candidates = append(out.Candidates, v)
	}
	return out
}
