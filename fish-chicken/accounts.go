package main

import (
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/Airiseina/local-plugins/fish-chicken/engines"
)

type Account struct {
	Platform, Name, Handle, Profile, Post, Title string
	Related                                      []string
	Artwork, Exact                               bool
	Score                                        float64
	engine                                       string
	exclude                                      bool
	hit                                          int
}

var handlePattern = regexp.MustCompile(`^[\pL\pN_.@-]{1,80}$`)

func safeURL(raw string) string {
	if len(raw) > 2048 {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	for _, part := range []string{"doubleclick", "googlesyndication", "googleadservices", "analytics", "tracking", "tracker", "ads.", "cdn.", "static.", "pbs.twimg.com", "pinterest"} {
		if strings.Contains(host, part) {
			return ""
		}
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".svg", ".css", ".js", ".ico", ".mp4", ".woff", ".avif":
		return ""
	}
	if u.Port() != "" {
		return ""
	}
	u.Scheme = "https"
	u.Host = host
	query := u.Query()
	kept := url.Values{}
	if hostIs(host, "gelbooru.com") || hostIs(host, "pixiv.net") {
		for _, key := range []string{"id", "page", "s", "illust_id", "mode"} {
			if value := query.Get(key); value != "" && len(value) < 40 {
				kept.Set(key, value)
			}
		}
	}
	u.RawQuery = kept.Encode()
	u.Fragment = ""
	return u.String()
}
func hostIs(host, domain string) bool { return host == domain || strings.HasSuffix(host, "."+domain) }
func normalizeAccount(c engines.Candidate, raw string) (Account, bool) {
	raw = safeURL(raw)
	if raw == "" {
		return Account{}, false
	}
	u, _ := url.Parse(raw)
	host := strings.ToLower(u.Hostname())
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	a := Account{Name: c.Name, Title: c.Title, Score: c.Similarity, Exact: c.Exact, Artwork: c.IsArtworkSite, engine: c.Engine, exclude: c.ExcludeFromConsensus}
	first := parts[0]
	set := func(platform, handle, profile string) {
		a.Platform = platform
		a.Handle = handle
		a.Profile = profile
		if raw != profile && strings.TrimRight(raw, "/") != profile {
			a.Post = raw
		}
	}
	switch {
	case hostIs(host, "twitter.com") || hostIs(host, "x.com"):
		if first == "" || strings.Contains("|home|search|i|intent|share|explore|hashtag|", "|"+strings.ToLower(first)+"|") {
			return a, false
		}
		set("Twitter/X", first, "https://x.com/"+first)
		if len(parts) == 1 {
			a.Post = ""
		}
	case hostIs(host, "weibo.com") || hostIs(host, "weibo.cn"):
		if first == "" || first == "search" || first == "share" {
			return a, false
		}
		if (first == "detail" || first == "status" || first == "comment") && len(parts) > 1 {
			a.Platform = "微博"
			a.Post = raw
			break
		}
		handle := first
		if (first == "u" || first == "n") && len(parts) > 1 {
			handle = parts[1]
		}
		set("微博", handle, "https://weibo.com/"+handle)
		if len(parts) == 1 {
			a.Post = ""
		}
		if first == "u" || first == "n" {
			a.Profile = "https://weibo.com/" + first + "/" + handle
			a.Post = ""
		}
	case hostIs(host, "bilibili.com"):
		if u.Hostname() == "space.bilibili.com" && first != "" {
			set("哔哩哔哩", first, "https://space.bilibili.com/"+first)
		} else if first == "video" && len(parts) > 1 {
			a.Platform = "哔哩哔哩"
			a.Post = raw
		} else if host == "t.bilibili.com" && first != "" {
			a.Platform = "哔哩哔哩"
			a.Post = raw
		} else {
			return a, false
		}
	case hostIs(host, "instagram.com"):
		if first == "" || first == "explore" || first == "accounts" {
			return a, false
		}
		if first == "p" || first == "reel" || first == "reels" {
			a.Platform = "Instagram"
			a.Post = raw
		} else {
			set("Instagram", first, "https://www.instagram.com/"+first)
			a.Post = ""
		}
	case hostIs(host, "pixiv.net"):
		a.Artwork = true
		a.Platform = "Pixiv"
		if first == "en" && len(parts) > 1 {
			parts = parts[1:]
			first = parts[0]
		}
		if first == "users" && len(parts) > 1 {
			a.Handle = parts[1]
			a.Profile = "https://www.pixiv.net/users/" + parts[1]
		} else if first == "artworks" && len(parts) > 1 {
			a.Post = raw
		} else if first == "member.php" && u.Query().Get("id") != "" {
			a.Handle = u.Query().Get("id")
			a.Profile = "https://www.pixiv.net/users/" + a.Handle
		} else if first == "member_illust.php" && u.Query().Get("illust_id") != "" {
			a.Post = "https://www.pixiv.net/artworks/" + u.Query().Get("illust_id")
		} else {
			return a, false
		}
	default:
		for _, site := range []struct{ domain, label string }{
			{"danbooru.donmai.us", "Danbooru"}, {"gelbooru.com", "Gelbooru"},
			{"yande.re", "Yandere"}, {"konachan.com", "Konachan"}, {"konachan.net", "Konachan"},
			{"zerochan.net", "Zerochan"}, {"anilist.co", "AniList"}, {"trace.moe", "trace moe"},
		} {
			if hostIs(host, site.domain) {
				a.Platform = site.label
				a.Post = raw
				a.Artwork = true
				break
			}
		}
		if a.Platform == "" {
			return a, false
		}
	}
	if a.Handle != "" && !handlePattern.MatchString(a.Handle) {
		return a, false
	}
	return a, true
}
func Converge(candidates []engines.Candidate, cfg Config) []Account {
	all := []Account{}
	for hit, c := range candidates {
		if c.Engine == "tracemoe" && c.Similarity < cfg.TraceMin {
			continue
		}
		urls := append([]string{c.AuthorURL, c.URL}, c.Related...)
		matches := []Account{}
		positions := map[string]int{}
		for _, raw := range urls {
			a, ok := normalizeAccount(c, raw)
			if !ok {
				continue
			}
			a.hit = hit
			if cfg.DropWeakPixiv && a.Artwork && c.Engine != "tracemoe" && a.Score < cfg.PixivMin {
				continue
			}
			if a.Handle == "" && a.Post != "" {
				merged := false
				for i := range matches {
					if matches[i].Platform == a.Platform && matches[i].Handle != "" {
						if matches[i].Post == "" {
							matches[i].Post = a.Post
						}
						merged = true
						break
					}
				}
				if merged {
					continue
				}
			}
			key := a.Platform + "|" + strings.ToLower(a.Handle)
			if a.Handle == "" {
				key += "|" + a.Post
			}
			if i, exists := positions[key]; exists {
				if matches[i].Post == "" {
					matches[i].Post = a.Post
				}
				continue
			}
			positions[key] = len(matches)
			matches = append(matches, a)
		}
		for i := range matches {
			for _, raw := range urls {
				if link := safeURL(raw); link != "" && link != matches[i].Profile && link != matches[i].Post {
					matches[i].Related = append(matches[i].Related, link)
				}
			}
		}
		all = append(all, matches...)
	}
	exact := false
	for _, a := range all {
		exact = exact || a.Exact
	}
	if exact {
		filtered := all[:0]
		for _, a := range all {
			if a.Exact {
				filtered = append(filtered, a)
			}
		}
		all = filtered
	}
	if cfg.StrictConsensus {
		consensus := personNameConsensus(all)
		for i := range all {
			if !all[i].Artwork {
				all[i].Name = consensus
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Artwork != all[j].Artwork {
			return !all[i].Artwork
		}
		return all[i].Score > all[j].Score
	})
	seen := map[string]int{}
	out := []Account{}
	for _, a := range all {
		key := a.Platform + "|" + strings.ToLower(a.Handle)
		if a.Handle == "" {
			key += "|" + a.Post
		}
		if i, ok := seen[key]; ok {
			if out[i].Post == "" {
				out[i].Post = a.Post
			}
			out[i].Related = append(out[i].Related, a.Related...)
			continue
		}
		seen[key] = len(out)
		out = append(out, a)
	}
	return out[:min(len(out), cfg.MaxAccounts)]
}

func personNameConsensus(accounts []Account) string {
	type evidence struct {
		name    string
		engines map[string]bool
		hits    map[int]bool
	}
	votes := map[string]*evidence{}
	sources := map[string]bool{}
	for _, a := range accounts {
		if a.Artwork || a.exclude {
			continue
		}
		key := strings.ToLower(strings.Join(strings.Fields(a.Name), ""))
		if key == "" {
			continue
		}
		if votes[key] == nil {
			votes[key] = &evidence{name: a.Name, engines: map[string]bool{}, hits: map[int]bool{}}
		}
		votes[key].engines[a.engine] = true
		// Several social URLs from one candidate still represent just one hit.
		votes[key].hits[a.hit] = true
		sources[a.engine] = true
	}
	winner := ""
	bestEngines, bestHits := 0, 0
	tied := false
	for _, vote := range votes {
		engineCount, hitCount := len(vote.engines), len(vote.hits)
		if engineCount > bestEngines || (engineCount == bestEngines && hitCount > bestHits) {
			winner, bestEngines, bestHits, tied = vote.name, engineCount, hitCount, false
		} else if engineCount == bestEngines && hitCount == bestHits {
			tied = true
		}
	}
	if tied || (len(sources) == 1 && len(votes) > 1 && bestHits < 2) {
		return ""
	}
	return winner
}
