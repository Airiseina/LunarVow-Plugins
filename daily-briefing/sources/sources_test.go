package sources

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func loopbackClient(server *httptest.Server) *http.Client {
	dest, _ := url.Parse(server.URL)
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		c := r.Clone(r.Context())
		u := *r.URL
		u.Scheme = dest.Scheme
		u.Host = dest.Host
		c.URL = &u
		c.Host = r.URL.Host
		c.Header.Set("X-Upstream-Host", r.URL.Hostname())
		return server.Client().Transport.RoundTrip(c)
	}), Timeout: time.Second}
}

var rssFixture = `<rss><channel><item><title>测试新闻</title><link>https://article.test/story</link><description><![CDATA[原始摘录<img src="//images.test/cover.jpg"/>]]></description><pubDate>Mon, 7 Dec 2026 08:00:00 +0800</pubDate></item></channel></rss>`
var jsonFixtures = map[string]string{
	"juejin":               `{"data":[{"content":{"title":"测试新闻","content_id":"42"}}]}`,
	"sspai":                `{"data":[{"id":42,"title":"测试新闻"}]}`,
	"nowcoder":             `{"data":{"result":[{"id":42,"uuid":"uuid42","type":74,"title":"测试新闻"}]}}`,
	"v2ex-share":           `{"items":[{"url":"https://article.test/story","title":"测试新闻","date_published":"2026-12-07T08:00:00Z"}]}`,
	"coolapk":              `{"data":[{"id":42,"editor_title":"测试新闻","message":"摘要","url":"/feed/42"}]}`,
	"zhihu":                `{"data":[{"target":{"link":{"url":"https://www.zhihu.com/question/42"},"title_area":{"text":"测试新闻"},"excerpt_area":{"text":"原生摘要"},"image_area":{"url":"//images.test/cover.jpg"}}}]}`,
	"baidu":                `<!--s-data:{"data":{"cards":[{"content":[{"word":"置顶","rawUrl":"https://article.test/top","isTop":true},{"word":"测试新闻","rawUrl":"https://article.test/story","desc":"原生摘要"}]}]}}-->`,
	"toutiao":              `{"data":[{"ClusterIdStr":"42","Title":"测试新闻","Image":{"url":"//images.test/cover.jpg"}}]}`,
	"tieba":                `{"data":{"bang_topic":{"topic_list":[{"topic_id":"42","topic_name":"测试新闻","topic_url":"https://article.test/story","topic_pic":"//images.test/cover.jpg"}]}}}`,
	"thepaper":             `{"data":{"hotNews":[{"contId":"42","name":"测试新闻","pic":"//images.test/cover.jpg"}]}}`,
	"ifeng":                `<script>var allData={"hotNews1":[{"url":"https://article.test/story","title":"测试新闻"}]};</script>`,
	"tencent-hot":          `{"data":{"tabs":[{"articleList":[{"id":"42","title":"测试新闻","link_info":{"url":"https://article.test/story"},"img":"//images.test/cover.jpg","desc":"原生摘要"}]}]}}`,
	"kuaishou":             `<script>window.__APOLLO_STATE__={"defaultClient":{"ROOT_QUERY":{"visionHotRank({\"page\":\"home\"})":{"id":"hot.rank"}},"hot.rank":{"items":[{"id":"item42"}]},"item42":{"name":"测试新闻"}}};</script>`,
	"douyin":               `{"data":{"word_list":[{"sentence_id":"42","word":"测试新闻"}]}}`,
	"cls-telegraph":        `{"data":{"roll_data":[{"id":42,"title":"测试新闻","is_ad":0}]}}`,
	"cls-depth":            `{"data":{"depth_list":[{"id":42,"title":"测试新闻"}]}}`,
	"cls-hot":              `{"data":[{"id":42,"title":"测试新闻"}]}`,
	"wallstreetcn-quick":   `{"data":{"items":[{"id":42,"title":"测试新闻","uri":"https://article.test/story"}]}}`,
	"wallstreetcn-news":    `{"data":{"items":[{"resource_type":"article","resource":{"id":42,"title":"测试新闻","uri":"https://article.test/story"}}]}}`,
	"wallstreetcn-hot":     `{"data":{"day_items":[{"id":42,"title":"测试新闻","uri":"https://article.test/story"}]}}`,
	"mktnews-flash":        `{"data":[{"id":"42","data":{"title":"测试新闻","content":"原生摘要","pic":"//images.test/cover.jpg"}}]}`,
	"jin10":                `var newest=[{"id":"42","data":{"title":"测试新闻","pic":"//images.test/cover.jpg"},"channel":[1]}];`,
	"xueqiu-hotstock":      `{"data":{"items":[{"code":"SH123","name":"测试新闻","ad":0}]}}`,
	"bilibili-hot-search":  `{"list":[{"keyword":"测试新闻","show_name":"测试新闻"}]}`,
	"bilibili-hot-video":   `{"data":{"list":[{"bvid":"BV42","title":"测试新闻","pic":"//images.test/cover.jpg","desc":"原生摘要"}]}}`,
	"bilibili-ranking":     `{"data":{"list":[{"bvid":"BV42","title":"测试新闻","pic":"//images.test/cover.jpg"}]}}`,
	"douban":               `{"items":[{"id":42,"title":"测试新闻","pic":{"large":"//images.test/cover.jpg"}}]}`,
	"qqvideo-tv-hotsearch": `{"data":{"card":{"children_list":{"list":{"cards":[{"id":"42","params":{"cid":"42","title":"测试新闻","image_url":"//images.test/cover.jpg","sub_title":"原生摘要"}}]}}}}}`,
	"iqiyi-hot-ranklist":   `{"items":[{"video":[{"data":[{"entity_id":42,"title":"测试新闻","page_url":"https://article.test/story","back_image":"//images.test/cover.jpg"}]}]}]}`,
	"dongqiudi":            `{"articles":[{"id":42,"title":"测试新闻","share":"https://article.test/story","thumb":"//images.test/cover.jpg"}]}`,
	"cankaoxiaoxi":         `{"list":[{"data":{"id":"42","title":"测试新闻","url":"https://article.test/story"}}]}`,
	"linuxdo-latest":       `{"topic_list":{"topics":[{"id":42,"title":"测试新闻","visible":true}]}}`,
	"linuxdo-hot":          `{"topic_list":{"topics":[{"id":42,"title":"测试新闻","visible":true}]}}`,
}
var htmlFixtures = map[string]string{
	"36kr-quick":            `<div class="newsflash-item"><a class="item-title" href="/newsflashes/42">测试新闻</a></div>`,
	"36kr-renqi":            `<div class="article-item-info"><a class="article-item-title" href="/p/42">测试新闻</a><a class="article-item-description">摘要</a></div>`,
	"ithome":                `<div id="list"><ul><li><a class="t" href="https://www.ithome.com/0/42.htm">测试新闻</a></li><li><a class="t" href="https://lapin.ithome.com/42">京东优惠广告</a></li></ul></div>`,
	"github-trending-today": `<main><article class="Box-row"><h2><a href="/owner/repository">测试新闻</a></h2><p>项目摘要</p></article></main>`,
	"hackernews":            `<table><tr class="athing" id="42"><td><span class="titleline"><a href="https://external.test/story">测试新闻</a></span></td></tr></table>`,
	"chongbuluo-hot":        `<div class="bmw"><table><tr><td class="common"><a class="xst" href="thread-42.html">测试新闻</a></td></tr></table></div>`,
	"weibo":                 `<div id="pl_top_realtimehot"><table><tr><td class="td-02"><a href="/weibo?q=test">测试新闻</a></td></tr></table></div>`,
	"gelonghui":             `<div class="article-content"><div class="detail-right"><a href="/news/42"><h2>测试新闻</h2></a></div></div>`,
	"fastbull-express":      `<div class="content-list news-list" data-href="/cn/fastshort/42"><span class="title_name">测试新闻</span></div>`,
	"fastbull-news":         `<a class="trending_type" href="/cn/news/42"><span class="title">测试新闻</span></a>`,
	"steam":                 `<table id="detailStats"><tr class="player_count_row"><td>1000</td><td><a class="gameLink" href="https://store.steampowered.com/app/42/">测试新闻</a></td></tr></table>`,
	"hupu":                  `<li class="bbs-sl-web-post-body"><a class="p-title" href="/42.html">测试新闻</a><img src="//images.test/cover.jpg"></li>`,
	"zaobao":                `<div class="list-block"><a class="item" href="/realtime/42"><span class="eps">测试新闻</span></a></div>`,
	"sputniknewscn":         `<div class="lenta__item"><a href="/42.html"><span class="lenta__item-text">测试新闻</span></a></div>`,
	"ghxi":                  `<ul class="post-loop"><li><h2 class="item-title"><a href="https://www.ghxi.com/42.html">测试新闻</a></h2><p class="item-excerpt">摘要</p></li></ul>`,
	"smzdm":                 `<div class="z-feed-title"><a href="https://post.smzdm.com/p/42">测试新闻</a></div>`,
}

func TestAll56CatalogAdaptersUsingOnlyLoopback(t *testing.T) {
	if len(Catalog()) != 56 {
		t.Fatal(len(Catalog()))
	}
	groups := map[string]int{}
	for _, m := range Catalog() {
		groups[m.Group]++
		if m.Interval < 2*time.Minute || m.Interval > 60*time.Minute {
			t.Fatal(m)
		}
	}
	for _, g := range []string{"tech", "china", "finance", "media", "world", "optional"} {
		if groups[g] == 0 {
			t.Fatal(g)
		}
	}
	native := map[string]bool{}
	for _, id := range []string{"zhihu", "toutiao", "tieba", "thepaper", "tencent-hot", "mktnews-flash", "jin10", "bilibili-hot-video", "bilibili-ranking", "douban", "qqvideo-tv-hotsearch", "iqiyi-hot-ranklist", "dongqiudi", "hupu"} {
		native[id] = true
	}
	for _, m := range Catalog() {
		t.Run(m.ID, func(t *testing.T) {
			d := definitions[m.ID]
			body, ok := jsonFixtures[m.ID]
			if !ok {
				body, ok = htmlFixtures[m.ID]
			}
			if !ok && d.format == "rss" {
				body = rssFixture
				ok = true
			}
			if !ok {
				t.Fatal("missing independent fixture")
			}
			if d.format == "gb" {
				b, e := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(body))
				if e != nil {
					t.Fatal(e)
				}
				body = string(b)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				host := r.Header.Get("X-Upstream-Host")
				if host == "login.douyin.com" || (host == "xueqiu.com" && r.URL.Path == "/hq") {
					http.SetCookie(w, &http.Cookie{Name: "anonymous", Value: "fixture-cookie", Path: "/"})
					fmt.Fprint(w, "ready")
					return
				}
				if m.ID == "douyin" || m.ID == "xueqiu-hotstock" {
					c, e := r.Cookie("anonymous")
					if e != nil || c.Value != "fixture-cookie" {
						t.Error("anonymous cookie missing")
					}
				}
				if strings.HasPrefix(m.ID, "cls-") {
					q := r.URL.Query()
					if q.Get("sign") == "" || q.Get("sign") != CLSSign(q) {
						t.Error("CLS signature missing")
					}
				}
				if m.ID == "coolapk" {
					if r.Header.Get("X-App-Id") != "com.coolapk.market" || !strings.Contains(r.Header.Get("X-App-Token"), "0x") {
						t.Error("Coolapk token missing")
					}
				}
				if m.ID == "qqvideo-tv-hotsearch" && r.Method != "POST" {
					t.Error("QQ Video must POST")
				}
				if m.ID == "weibo" && !strings.HasPrefix(r.Header.Get("Cookie"), "SUB=") {
					t.Error("visitor cookie missing")
				}
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			items, e := NewRegistry().Fetch(t.Context(), m.ID, Options{Client: loopbackClient(server)})
			if e != nil || len(items) == 0 || items[0].Title != "测试新闻" {
				t.Fatalf("bad fixture result: %+v %v", items, e)
			}
			if m.ID == "ithome" && len(items) != 1 {
				t.Fatal("coupon advertisement retained")
			}
			if native[m.ID] && (len(items[0].Images) == 0 || items[0].Images[0] != "https://images.test/cover.jpg") {
				t.Fatal("native cover lost", items[0])
			}
			for _, it := range items {
				if !valid(it.URL) {
					t.Fatal(it.URL)
				}
			}
		})
	}
}
func TestSignatureGoldenVectors(t *testing.T) {
	v := url.Values{"sv": {"7.7.5"}, "os": {"web"}, "appName": {"CailianpressWeb"}}
	if got := CLSSign(v); got != "9c11221af4f6b47b253098a8b9957b8f" {
		t.Fatal(got)
	}
	if got := CoolapkToken("fixture-device", time.Unix(1700000000, 0)); got != "d7d89ac58c68fdc2a8790f532b5de2e0fixture-device0x6553f100" {
		t.Fatal(got)
	}
}

func TestCoolapkAndroidHeadersAndDeviceID(t *testing.T) {
	when := time.Unix(1700000000, 0)
	tokenPattern := regexp.MustCompile(`^[0-9a-f]{32}([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})0x[0-9a-f]+$`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const wantUA = "Dalvik/2.1.0 (Linux; U; Android 10; Redmi K30 5G MIUI/V12.0.3.0.QGICMXM) (#Build; Redmi; Redmi K30 5G; QKQ1.191222.002 test-keys; 10) +CoolMarket/11.0-2101202"
		if r.UserAgent() != wantUA {
			t.Error("Coolapk Android User-Agent missing")
		}
		token := r.Header.Get("X-App-Token")
		parts := tokenPattern.FindStringSubmatch(token)
		if len(parts) != 2 {
			t.Error("Coolapk device ID must use 8-4-4-4-12 hexadecimal segments")
		} else if token != CoolapkToken(parts[1], when) {
			t.Error("Coolapk token does not match its device ID and timestamp")
		}
		fmt.Fprint(w, jsonFixtures["coolapk"])
	}))
	defer server.Close()
	if items, err := NewRegistry().Fetch(t.Context(), "coolapk", Options{Client: loopbackClient(server), Now: when}); err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
}

func TestAssignedScriptAnchors(t *testing.T) {
	for _, id := range []string{"ifeng", "jin10"} {
		t.Run(id, func(t *testing.T) {
			marker := "allData"
			if id == "jin10" {
				marker = "newest"
			}
			body := strings.Replace(jsonFixtures[id], "var "+marker+"=", "var\n"+marker+" \t= ", 1)
			prelude := `/* allData newest {decoy} */ <script>const label="allData newest";</script>`
			items, err := definitions[id].parse([]byte(prelude + body))
			if err != nil || len(items) != 1 || items[0].Title != "测试新闻" {
				t.Fatal("assignment anchor selected a preceding substring", items, err)
			}
			if _, err := definitions[id].parse([]byte(prelude + "var " + marker + "Suffix = {};")); err == nil {
				t.Fatal("accepted a different variable name")
			}
		})
	}
}
func TestFallbacksAndOptionalTokens(t *testing.T) {
	var hnFallback, phGraph, weiboOverride atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Header.Get("X-Upstream-Host")
		switch {
		case host == "news.ycombinator.com":
			w.WriteHeader(503)
		case host == "hnrss.org":
			hnFallback.Add(1)
			fmt.Fprint(w, rssFixture)
		case host == "api.producthunt.com":
			phGraph.Add(1)
			if r.Header.Get("Authorization") != "Bearer fixture-product-token" {
				t.Error("GraphQL auth")
			}
			fmt.Fprint(w, `{"data":{"posts":{"edges":[{"node":{"id":"42","name":"测试新闻","url":"https://www.producthunt.com/posts/test","tagline":"摘要","thumbnail":{"url":"//images.test/cover.jpg"}}}]}}}`)
		case host == "s.weibo.com":
			if r.Header.Get("Cookie") != "SUB=fixture-override" {
				t.Error("override lost")
			}
			weiboOverride.Add(1)
			fmt.Fprint(w, htmlFixtures["weibo"])
		default:
			t.Error("unexpected non-fixture endpoint")
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	client := loopbackClient(server)
	r := NewRegistry()
	if items, e := r.Fetch(t.Context(), "hackernews", Options{Client: client}); e != nil || len(items) == 0 {
		t.Fatal(e)
	}
	if items, e := r.Fetch(t.Context(), "producthunt", Options{Client: client, ProductHuntToken: "fixture-product-token"}); e != nil || len(items) == 0 {
		t.Fatal(e)
	}
	if _, e := r.Fetch(t.Context(), "weibo", Options{Client: client, WeiboCookie: "SUB=fixture-override"}); e != nil {
		t.Fatal(e)
	}
	if hnFallback.Load() != 1 || phGraph.Load() != 1 || weiboOverride.Load() != 1 {
		t.Fatal("fallback or token path missing")
	}
}
func TestTTLHitSingleFlightStaleFallbackAndExpiry(t *testing.T) {
	var calls atomic.Int32
	var failed atomic.Bool
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if failed.Load() {
			w.WriteHeader(503)
			return
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		fmt.Fprint(w, jsonFixtures["zhihu"])
	}))
	defer server.Close()
	r := NewRegistry()
	now := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	r.Now = func() time.Time { return now }
	o := Options{Client: loopbackClient(server)}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := r.Fetch(context.Background(), "zhihu", o); e != nil {
				t.Error(e)
			}
		}()
	}
	<-entered
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("single-flight missed", calls.Load())
	}
	cached, e := r.Fetch(t.Context(), "zhihu", o)
	if e != nil {
		t.Fatal(e)
	}
	cached[0].Images[0] = "mutated"
	again, _ := r.Fetch(t.Context(), "zhihu", o)
	if again[0].Images[0] == "mutated" {
		t.Fatal("cache not copied")
	}
	if calls.Load() != 1 {
		t.Fatal("TTL miss")
	}
	failed.Store(true)
	now = now.Add(10 * time.Minute)
	if items, e := r.Fetch(t.Context(), "zhihu", o); e != nil || len(items) == 0 {
		t.Fatal("stale fallback failed", e)
	}
	now = now.Add(2 * time.Hour)
	if _, e := r.Fetch(t.Context(), "zhihu", o); e == nil {
		t.Fatal("expired stale cache used")
	}
}
func TestSixGlobalSlotsAndParentDeadline(t *testing.T) {
	r := NewRegistry()
	var active, peak atomic.Int32
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, e := r.Cached(t.Context(), fmt.Sprint(i), time.Minute, func(ctx context.Context) ([]Item, error) {
				n := active.Add(1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
				defer active.Add(-1)
				time.Sleep(5 * time.Millisecond)
				return []Item{{Title: "test", URL: "https://article.test"}}, nil
			})
			if e != nil {
				t.Error(e)
			}
		}(i)
	}
	wg.Wait()
	if peak.Load() != 6 {
		t.Fatal(peak.Load())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, e := r.Cached(ctx, "timeout", time.Minute, func(ctx context.Context) ([]Item, error) { <-ctx.Done(); return nil, ctx.Err() })
	if e == nil || time.Since(start) > time.Second {
		t.Fatal("deadline ignored")
	}
}
func TestHTMLAndSizeSafetyAndXPlaceholder(t *testing.T) {
	_, imgs := ExtractHTML([]byte(`<meta name="twitter:image" content="//images.test/twitter.jpg"><img src="/icon.png"><img width="1" src="/tracking.png"><img src="/photo.jpg">`), "https://article.test/story")
	if len(imgs) != 2 || imgs[0] != "https://images.test/twitter.jpg" {
		t.Fatal(imgs)
	}
	if items, e := FetchX(t.Context(), XOptions{Enabled: true, Proxy: "http://invalid.local", AuthToken: "secret", Users: []string{"test"}}); e != nil || len(items) != 0 {
		t.Fatal("X placeholder did work")
	}
	for _, size := range []int{(512 << 10) + 1, 4 << 20, (4 << 20) + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, strings.Repeat("x", size))
			}))
			defer server.Close()
			body, err := request(t.Context(), server.Client(), http.MethodGet, server.URL, nil, nil)
			if size > 4<<20 {
				if err == nil || err.Error() != "信源超过 4 MiB" {
					t.Fatal("source body limit not enforced", err)
				}
			} else if err != nil || len(body) != size {
				t.Fatal("source body within 4 MiB was rejected", len(body), err)
			}
		})
	}
	if _, e := feed([]byte(`<!DOCTYPE rss [<!ENTITY x SYSTEM "file:///private">]><rss><channel><item><title>&x;</title></item></channel></rss>`), "https://article.test"); e == nil {
		t.Fatal("entity accepted")
	}
}

func TestExtractHTMLPrefersArticleAndSkipsPageNoise(t *testing.T) {
	body := strings.Repeat("完整事实正文", 500)
	noise := `<script>脚本噪声</script><style>样式噪声</style><noscript>替代噪声</noscript><nav>导航噪声</nav><header>页眉噪声</header><footer>页脚噪声</footer><aside>侧栏噪声</aside><svg><text>图标噪声</text></svg>`
	for _, tag := range []string{"article", "main"} {
		raw := `<html><head><title>页面标题</title><meta property="og:image" content="/cover.jpg"></head><body><p>页面其他内容</p>` + noise + `<` + tag + `>` + body + noise + `<img src="/photo.jpg"></` + tag + `></body></html>`
		got, imgs := ExtractHTML([]byte(raw), "https://article.test/story")
		if got != string([]rune(body)[:2000]) || len(imgs) != 2 || imgs[1] != "https://article.test/photo.jpg" {
			t.Fatal(tag, got, imgs)
		}
	}
	got, _ := ExtractHTML([]byte(`<body>`+noise+`<article>短正文</article><p>页面补充</p></body>`), "https://article.test/story")
	if got != "短正文 页面补充" {
		t.Fatal("short article did not fall back to body", got)
	}
}
