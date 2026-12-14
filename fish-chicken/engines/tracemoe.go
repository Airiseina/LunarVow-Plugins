package engines

import (
	"context"
	"encoding/json"
	"fmt"
)

func (s *Service) TraceMoe(ctx context.Context, in Request, o Options) Result {
	c, err := s.client(o, 0)
	if err != nil {
		return degraded("代理配置无效")
	}
	defer c.CloseIdleConnections()
	req, err := multipartRequest(ctx, s.Endpoints.TraceMoe, "image", in.Image, nil)
	if err != nil {
		return degraded("无法创建请求")
	}
	var body struct {
		Error  string `json:"error"`
		Result []struct {
			Anilist struct {
				ID    int                                               `json:"id"`
				Title struct{ Chinese, Native, Romaji, English string } `json:"title"`
			} `json:"anilist"`
			Episode    json.RawMessage `json:"episode"`
			From       float64         `json:"from"`
			Similarity float64         `json:"similarity"`
		} `json:"result"`
	}
	if err = jsonRead(c, req, &body); err != nil {
		return degraded(err.Error())
	}
	if body.Error != "" {
		return degraded("trace.moe 接口暂不可用")
	}
	out := Result{}
	for _, r := range body.Result[:min(len(body.Result), 50)] {
		if r.Similarity < o.TraceMin {
			continue
		}
		title := r.Anilist.Title.Chinese
		if title == "" {
			title = r.Anilist.Title.Native
		}
		if title == "" {
			title = r.Anilist.Title.Romaji
		}
		if title == "" {
			title = r.Anilist.Title.English
		}
		seconds := int(max(0, r.From))
		timestamp := fmt.Sprintf("%02d分%02d秒", seconds/60, seconds%60)
		if seconds >= 3600 {
			timestamp = fmt.Sprintf("%d小时%02d分%02d秒", seconds/3600, seconds/60%60, seconds%60)
		}
		episode := string(r.Episode)
		if episode == "" || episode == "null" {
			episode = "未知"
		}
		if len(episode) > 32 {
			episode = "未知"
		}
		out.Candidates = append(out.Candidates, Candidate{Engine: "tracemoe", Title: fmt.Sprintf("%s 第%s集 %s", text(title), episode, timestamp), URL: fmt.Sprintf("https://anilist.co/anime/%d", r.Anilist.ID), Similarity: similarity(r.Similarity), IsArtworkSite: true, ExcludeFromConsensus: true})
	}
	return out
}
