package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/Airiseina/LunarVow/sdk/external"
)

func sanitize(value string) string {
	return strings.NewReplacer(".", "点", ":", "冒号", "\r", " ", "\n", " ").Replace(value)
}
func Reply(accounts []Account, notes []string, elapsed time.Duration, cached bool) external.ChatToolResponse {
	lines := []string{}
	onlyArtwork := len(accounts) > 0
	relatedCount := 0
	seen := map[string]bool{}
	for _, a := range accounts {
		onlyArtwork = onlyArtwork && a.Artwork
		lines = append(lines, "平台："+sanitize(a.Platform))
		if a.Name != "" {
			lines = append(lines, "名字："+sanitize(a.Name))
		}
		if a.Handle != "" {
			lines = append(lines, "账号："+sanitize(a.Handle))
		}
		if a.Title != "" && a.Artwork {
			lines = append(lines, "作品："+sanitize(a.Title))
		}
		for _, link := range []struct{ label, value string }{{"主页", a.Profile}, {"原帖", a.Post}} {
			if u := safeURL(link.value); u != "" {
				lines = append(lines, link.label+"："+sanitize(u))
				seen[u] = true
			}
		}
		for _, raw := range a.Related {
			u := safeURL(raw)
			if u != "" && !seen[u] && relatedCount < 2 {
				lines = append(lines, "相关链接："+sanitize(u))
				relatedCount++
				seen[u] = true
			}
		}
		lines = append(lines, "")
	}
	if len(accounts) == 0 {
		lines = append(lines, "暂未找到可信的出处或账号")
	}
	if onlyArtwork {
		lines = append(lines, "提示：当前仅命中画作/图库站，可能并非真人 Coser 账号")
	}
	for _, note := range notes {
		lines = append(lines, "提示："+sanitize(note))
	}
	footer := fmt.Sprintf("耗时 %.1fs", max(0, elapsed.Seconds()))
	if cached {
		footer += "（命中缓存）"
	}
	lines = append(lines, footer)
	return external.ChatToolResponse{ReplyText: strings.Join(lines, "\n"), QuoteOrigin: true}
}
