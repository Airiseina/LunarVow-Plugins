package sources

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/simplifiedchinese"
)

type htmlSpec struct{ Row, Link, Title, Excerpt string }

var (
	ifengAssignment = regexp.MustCompile(`\bvar\s+allData\s*=`)
	jin10Assignment = regexp.MustCompile(`\bvar\s+newest\s*=`)
)

// CLSSign matches the public web API's md5(hex(sha1(sorted URLSearchParams))).
func CLSSign(params url.Values) string {
	v := url.Values{}
	for k, values := range params {
		v[k] = append([]string{}, values...)
	}
	v.Del("sign")
	h := sha1.Sum([]byte(v.Encode()))
	sum := md5.Sum([]byte(hex.EncodeToString(h[:])))
	return hex.EncodeToString(sum[:])
}
func CoolapkToken(device string, now time.Time) string {
	stamp := strconv.FormatInt(now.Unix(), 10)
	a := md5.Sum([]byte(stamp))
	raw := "token://com.coolapk.market/c67ef5943784d09750dcfbb31020f0ab?" + hex.EncodeToString(a[:]) + "$" + device + "&com.coolapk.market"
	h := md5.Sum([]byte(base64.StdEncoding.EncodeToString([]byte(raw))))
	return hex.EncodeToString(h[:]) + device + fmt.Sprintf("0x%x", now.Unix())
}
func decodeJSON(b []byte, assigned bool) (any, error) {
	if assigned {
		start := bytes.IndexAny(b, "[{")
		if start < 0 {
			return nil, errors.New("页面未包含数据")
		}
		b = b[start:]
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return nil, errors.New("数据 JSON 无效")
	}
	return v, nil
}
func (d definition) parse(raw []byte) ([]Item, error) {
	switch d.format {
	case "rss":
		return feed(raw, d.endpoint)
	case "html", "gb":
		if d.format == "gb" {
			var e error
			raw, e = simplifiedchinese.GB18030.NewDecoder().Bytes(raw)
			if e != nil {
				return nil, errors.New("GB18030 解码失败")
			}
		}
		return d.parseHTML(raw)
	}
	if d.format == "baidu" {
		i := bytes.Index(raw, []byte("<!--s-data:"))
		if i < 0 {
			return nil, errors.New("百度页面缺少数据")
		}
		raw = raw[i+len("<!--s-data:"):]
	}
	if d.format == "assigned" {
		anchor := ifengAssignment
		if d.ID == "jin10" {
			anchor = jin10Assignment
		}
		location := anchor.FindIndex(raw)
		if location == nil {
			return nil, errors.New("页面缺少数据")
		}
		raw = raw[location[1]:]
	}
	if d.format == "kuaishou" {
		i := bytes.Index(raw, []byte("__APOLLO_STATE__"))
		if i < 0 {
			return nil, errors.New("页面缺少快手数据")
		}
		raw = raw[i+len("__APOLLO_STATE__"):]
	}
	data, e := decodeJSON(raw, d.format != "json")
	if e != nil {
		return nil, e
	}
	list := rows(data, d.rows)
	if d.format == "kuaishou" {
		client := value(data, "defaultClient")
		root := value(client, "ROOT_QUERY")
		key := str(root, `visionHotRank({"page":"home"}).id`)
		rank := value(client, key)
		out := []Item{}
		for _, ref := range rows(rank, "items") {
			m := value(client, str(ref, "id"))
			if str(m, "tagType") == "置顶" {
				continue
			}
			title := str(m, "name")
			if title != "" {
				out = append(out, Item{Title: clip(title, 300), URL: "https://www.kuaishou.com/search/video?searchKey=" + url.QueryEscape(title)})
			}
		}
		return out, nil
	}
	out := []Item{}
	for _, row := range list {
		m := row
		if d.ID == "qqvideo-tv-hotsearch" {
			m = value(row, "params")
		}
		if d.ID == "cankaoxiaoxi" {
			m = value(row, "data")
		}
		if d.ID == "wallstreetcn-news" {
			if str(row, "resource_type") == "ad" || str(row, "resource_type") == "theme" {
				continue
			}
			m = value(row, "resource")
			if str(m, "type") == "live" {
				continue
			}
		}
		if d.ID == "producthunt" {
			m = value(row, "node")
		}
		if str(m, "is_ad") == "1" || str(m, "ad") == "1" || value(m, "isTop") == true {
			continue
		}
		if strings.HasPrefix(d.ID, "linuxdo-") && (value(m, "pinned") == true || value(m, "archived") == true || value(m, "visible") == false) {
			continue
		}
		if d.ID == "jin10" {
			skip := false
			if a, ok := value(m, "channel").([]any); ok {
				for _, x := range a {
					skip = skip || fmt.Sprint(x) == "5"
				}
			}
			if skip {
				continue
			}
		}
		id := str(m, "id", "contId", "entity_id", "content.content_id", "ClusterIdStr", "sentence_id", "code")
		if strings.HasPrefix(d.ID, "bilibili-") {
			id = str(m, "bvid", "aid", "id")
		}
		if d.ID == "qqvideo-tv-hotsearch" {
			id = str(m, "cid")
			if id == "" {
				id = str(row, "id")
			}
		}
		title := str(m, "target.title_area.text", "content.title", "data.title", "editor_title", "Title", "title", "topic_name", "show_name", "word", "display_name", "name", "brief", "data.content", "content_text", "content_short", "message")
		link := str(m, "target.link.url", "link_info.url", "page_url", "rawUrl", "topic_url", "share", "shareurl", "uri", "url", "link")
		if d.ID == "coolapk" {
			link = absolute("https://www.coolapk.com", link)
		}
		if d.ID == "bilibili-hot-search" {
			title = str(m, "show_name", "keyword")
			link = "https://search.bilibili.com/all?keyword=" + url.QueryEscape(str(m, "keyword"))
		}
		if d.ID == "nowcoder" && str(m, "type") == "74" {
			link = "https://www.nowcoder.com/feed/main/detail/" + str(m, "uuid")
		}
		if link == "" && id != "" && d.link != "" {
			link = fmt.Sprintf(d.link, id)
		}
		if d.ID == "producthunt" && link == "" {
			link = "https://www.producthunt.com/posts/" + str(m, "slug")
		}
		link = absolute(d.endpoint, link)
		plain, _ := htmlText(title, link)
		title = plain
		if title == "" || link == "" {
			continue
		}
		description := str(m, "target.excerpt_area.text", "data.content", "description", "desc", "summary", "card_subtitle", "tagline", "sub_title", "content_text", "content_short", "brief", "excerpt")
		description, _ = htmlText(description, link)
		imgs := []string{}
		for _, path := range []string{"target.image_area.url", "Image.url", "pic.large", "pic", "topic_pic", "topic_pic.url", "topic_pic_url", "pic_url", "picUrl", "coverImg", "picList.0.picUrl", "img_list.0.url", "topic_image", "image", "image_url", "cover", "sharePic", "img", "thumb", "back_image", "data.pic", "thumbnail.url", "image_area.url", "head_article.img", "coverUrl", "cover_url", "image_list.0.url"} {
			if u := usableImage(link, str(m, path)); u != "" {
				imgs = append(imgs, u)
			}
			if len(imgs) == 6 {
				break
			}
		}
		out = append(out, Item{Title: clip(title, 300), URL: link, Text: clip(description, 1200), Images: imgs, Published: date(str(m, "created_at", "pubDate", "publishTime", "time", "date_published"))})
		if len(out) == 30 {
			break
		}
	}
	return out, nil
}
func (d definition) parseHTML(raw []byte) ([]Item, error) {
	doc, e := html.Parse(bytes.NewReader(raw))
	if e != nil {
		return nil, errors.New("HTML 无效")
	}
	out := []Item{}
	for _, row := range query(doc, d.html.Row) {
		a := first(row, d.html.Link)
		if match(row, d.html.Link) {
			a = row
		}
		if a == nil {
			continue
		}
		title := text(a)
		if d.html.Title != "" {
			title = text(first(a, d.html.Title))
			if title == "" {
				title = text(first(row, d.html.Title))
			}
		}
		link := attr(a, "href")
		if d.ID == "fastbull-express" {
			link = attr(row, "data-href")
			if link == "" {
				for _, v := range query(row, "*") {
					link = attr(v, "data-href")
					if link == "" {
						link = attr(v, "data-id")
					}
					if link != "" {
						break
					}
				}
			}
			if link != "" && !strings.HasPrefix(link, "/") {
				link = "/cn/fastshort/" + link
			}
		}
		if d.ID == "hackernews" {
			link = "https://news.ycombinator.com/item?id=" + attr(row, "id")
		}
		link = absolute(d.endpoint, link)
		if link == "" || title == "" {
			continue
		}
		if d.ID == "ithome" {
			ad := strings.Contains(link, "lapin")
			for _, word := range []string{"神券", "优惠", "补贴", "京东"} {
				ad = ad || strings.Contains(title, word)
			}
			if ad {
				continue
			}
		}
		excerpt := text(first(row, d.html.Excerpt))
		_, imgs := htmlText(renderNode(row), link)
		out = append(out, Item{Title: clip(title, 300), URL: link, Text: clip(excerpt, 1200), Images: imgs})
		if len(out) == 30 {
			break
		}
	}
	return out, nil
}
func renderNode(n *html.Node) string {
	var b strings.Builder
	_ = html.Render(&b, n)
	return b.String()
}
func bootstrap(ctx context.Context, o Options, raw string) (Options, string, error) {
	h := *o.Client
	h.Jar, _ = cookiejar.New(nil)
	o.Client = &h
	q, e := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if e != nil {
		return o, "", errors.New("匿名请求失败")
	}
	q.Header.Set("User-Agent", "Mozilla/5.0")
	res, e := h.Do(q)
	if e != nil {
		return o, "", errors.New("匿名 Cookie 暂不可用")
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 512<<10))
	if res.StatusCode >= 400 {
		return o, "", errors.New("匿名 Cookie 暂不可用")
	}
	parts := []string{}
	for _, c := range res.Cookies() {
		if c.Value != "" {
			parts = append(parts, c.Name+"="+c.Value)
		}
	}
	return o, strings.Join(parts, "; "), nil
}
func (d definition) fetch(ctx context.Context, o Options) ([]Item, error) {
	endpoint := strings.ReplaceAll(strings.ReplaceAll(d.endpoint, "{date}", o.Now.Format("2006-01-02")), "{millis}", strconv.FormatInt(o.Now.UnixMilli(), 10))
	headers := map[string]string{}
	if strings.HasPrefix(d.ID, "cls-") {
		u, _ := url.Parse(endpoint)
		v := u.Query()
		v.Set("appName", "CailianpressWeb")
		v.Set("os", "web")
		v.Set("sv", "7.7.5")
		if d.ID == "cls-telegraph" {
			v.Set("last_time", strconv.FormatInt(o.Now.Unix(), 10))
			v.Set("refresh_type", "1")
			v.Set("rn", "30")
		}
		v.Set("sign", CLSSign(v))
		u.RawQuery = v.Encode()
		endpoint = u.String()
		headers["Referer"] = "https://www.cls.cn/telegraph"
	}
	if d.ID == "coolapk" {
		device := make([]byte, 16)
		if _, e := rand.Read(device); e != nil {
			return nil, errors.New("设备标识生成失败")
		}
		deviceID := fmt.Sprintf("%x-%x-%x-%x-%x", device[0:4], device[4:6], device[6:8], device[8:10], device[10:16])
		headers["X-App-Token"] = CoolapkToken(deviceID, o.Now)
		headers["User-Agent"] = "Dalvik/2.1.0 (Linux; U; Android 10; Redmi K30 5G MIUI/V12.0.3.0.QGICMXM) (#Build; Redmi; Redmi K30 5G; QKQ1.191222.002 test-keys; 10) +CoolMarket/11.0-2101202"
		headers["X-App-Id"] = "com.coolapk.market"
		headers["X-App-Version"] = "11.0"
		headers["X-Api-Version"] = "11"
		headers["X-App-Code"] = "2101202"
		headers["X-Sdk-Int"] = "29"
		headers["X-Sdk-Locale"] = "zh-CN"
		headers["X-Requested-With"] = "XMLHttpRequest"
	}
	if d.ID == "douyin" || d.ID == "xueqiu-hotstock" {
		boot := "https://login.douyin.com/"
		if d.ID == "xueqiu-hotstock" {
			boot = "https://xueqiu.com/hq"
		}
		var cookie string
		var e error
		o, cookie, e = bootstrap(ctx, o, boot)
		if e != nil {
			return nil, e
		}
		headers["Cookie"] = cookie
	}
	if d.ID == "weibo" {
		headers["Cookie"] = o.WeiboCookie
		if headers["Cookie"] == "" {
			headers["Cookie"] = "SUB=_2AkMWIuNSf8NxqwJRmP8dy2rhaoV2ygrEieKgfhKJJRMxHRl-yT9jqk86tRB6PaLNvQZR6zYUcYVT1zSjoSreQHidcUq7"
		}
		headers["Referer"] = endpoint
	}
	if d.ID == "douban" {
		headers["Referer"] = "https://movie.douban.com/"
	}
	if d.ID == "iqiyi-hot-ranklist" {
		headers["Referer"] = "https://www.iqiyi.com"
	}
	if d.ID == "mktnews-flash" {
		headers["Origin"] = "https://mktnews.net"
		headers["Referer"] = "https://mktnews.net/"
	}
	if d.ID == "tencent-hot" {
		headers["Referer"] = "https://news.qq.com/"
	}
	if d.ID == "producthunt" && o.ProductHuntToken != "" {
		body := `{"query":"query { posts(first:30, order:RANKING) { edges { node { id name tagline url slug thumbnail { url } } } } }"}`
		b, e := request(ctx, o.Client, "POST", "https://api.producthunt.com/v2/api/graphql", strings.NewReader(body), map[string]string{"Authorization": "Bearer " + o.ProductHuntToken, "Content-Type": "application/json"})
		if e == nil {
			api := d
			api.format = "json"
			api.rows = "data.posts.edges"
			items, er := api.parse(b)
			if er == nil && len(items) > 0 {
				return items, nil
			}
		}
	}
	if d.ID == "qqvideo-tv-hotsearch" {
		body := `{"page_params":{"rank_channel_id":"100113","rank_name":"HotSearch","rank_page_size":"30","tab_mvl_sub_mod_id":"792ac_19e77Sub_1b2","tab_name":"热搜榜","tab_type":"hot_rank","tab_vl_data_src":"f5200deb4596bbf3","page_id":"scms_shake","page_type":"scms_shake","source_key":"","tag_id":"","tag_type":"","new_mark_label_enabled":"1"},"page_context":{"page_index":"1"},"flip_info":{"page_strategy_id":"","page_module_id":"792ac_19e77","module_strategy_id":{},"sub_module_id":"20251106065177","flip_params":{"is_mvl":"1","mvl_sub_mod_id":"20251106065177","page_id":"scms_shake","page_num":"0","page_type":"scms_shake","source_key":"100113"},"relace_children_key":[]}}`
		b, e := request(ctx, o.Client, "POST", endpoint, strings.NewReader(body), map[string]string{"Content-Type": "application/json", "Referer": "https://v.qq.com/"})
		if e != nil {
			return nil, e
		}
		return d.parse(b)
	}
	if d.ID == "v2ex-share" || d.ID == "cankaoxiaoxi" {
		paths := []string{"create", "ideas", "programmer", "share"}
		if d.ID == "cankaoxiaoxi" {
			paths = []string{"zhongguo", "guandian", "gj"}
		}
		all := []Item{}
		for _, p := range paths {
			u := "https://www.v2ex.com/feed/" + p + ".json"
			if d.ID == "cankaoxiaoxi" {
				u = "http://china.cankaoxiaoxi.com/json/channel/" + p + "/list.json"
			}
			b, e := get(ctx, o, u, headers)
			if e != nil {
				continue
			}
			items, e := d.parse(b)
			if e == nil {
				all = append(all, items...)
			}
		}
		if len(all) == 0 {
			return nil, errors.New("信源暂不可用")
		}
		return all[:min(30, len(all))], nil
	}
	b, e := get(ctx, o, endpoint, headers)
	if e == nil {
		items, er := d.parse(b)
		if er == nil && len(items) > 0 {
			return items, nil
		}
		e = errors.New("信源为空或解析失败")
	}
	if d.ID == "hackernews" {
		rss, er := get(ctx, o, "https://hnrss.org/frontpage?count=30", nil)
		if er == nil {
			return feed(rss, "https://hnrss.org/frontpage")
		}
	}
	if d.ID == "36kr-renqi" {
		fallback := definitions["36kr-quick"]
		return fallback.fetch(ctx, o)
	}
	return nil, e
}
