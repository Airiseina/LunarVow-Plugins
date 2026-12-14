package engines

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func mockService(t *testing.T, handler http.HandlerFunc) *Service {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	s := NewService()
	s.Endpoints = Endpoints{server.URL, server.URL, server.URL, server.URL, server.URL, server.URL}
	return s
}
func TestSauceNAOMultipartAndParse(t *testing.T) {
	s := mockService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error(r.Method)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		if r.FormValue("output_type") != "2" || r.FormValue("db") != "999" || r.FormValue("api_key") != "sauce-private-key" {
			t.Error("missing form values")
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
		} else {
			f.Close()
		}
		fmt.Fprint(w, `{"header":{"status":0},"results":[{"header":{"similarity":"93.5"},"data":{"member_name":"作者","member_id":123,"title":"作品","ext_urls":["https://www.pixiv.net/artworks/42","https://twitter.com/coser/status/1","https://weibo.com/u/42","https://space.bilibili.com/42","https://danbooru.donmai.us/posts/42","https://gelbooru.com/index.php?id=42"]}}]}`)
	})
	result := s.SauceNAO(context.Background(), Request{Image: []byte("image")}, Options{SauceKey: "sauce-private-key"})
	if result.Degraded || len(result.Candidates) != 1 {
		t.Fatal(result)
	}
	c := result.Candidates[0]
	if c.Similarity != 0.935 || c.Name != "作者" || c.AuthorURL != "https://www.pixiv.net/users/123" || len(c.Related) != 5 {
		t.Fatal(c)
	}
}
func TestTraceMoeThresholdAndMetadata(t *testing.T) {
	s := mockService(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		if _, _, err := r.FormFile("image"); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, `{"result":[{"anilist":{"id":1,"title":{"chinese":"中文片名","native":"日文","romaji":"romaji"}},"episode":2,"from":83.2,"similarity":0.9},{"anilist":{"id":2,"title":{"native":"低相似"}},"similarity":0.87}]}`)
	})
	result := s.TraceMoe(context.Background(), Request{Image: []byte("img")}, Options{TraceMin: 0.88})
	if result.Degraded || len(result.Candidates) != 1 {
		t.Fatal(result)
	}
	c := result.Candidates[0]
	if !c.ExcludeFromConsensus || !c.IsArtworkSite || !strings.Contains(c.Title, "中文片名 第2集 01分23秒") {
		t.Fatal(c)
	}
}
func TestTraceMoeHourTimestampHasNoColons(t *testing.T) {
	s := mockService(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"result":[{"anilist":{"id":1,"title":{"native":"片名"}},"episode":3,"from":3723,"similarity":0.99}]}`)
	})
	result := s.TraceMoe(context.Background(), Request{Image: []byte("img")}, Options{TraceMin: 0.88})
	if result.Degraded || len(result.Candidates) != 1 {
		t.Fatal(result)
	}
	if title := result.Candidates[0].Title; !strings.Contains(title, "1小时02分03秒") || strings.Contains(title, ":") {
		t.Fatal(title)
	}
}
func TestIQDBHTMLAndNoMatches(t *testing.T) {
	s := mockService(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, `<html><table><tr><td><a href="//danbooru.donmai.us/posts/42">match</a></td></tr><tr><td>91.5% similarity</td></tr></table><table><a href="https://iqdb.org/">home</a></table></html>`)
	})
	r := s.IQDBSearch(context.Background(), Request{Image: []byte("i")}, Options{})
	if r.Degraded || len(r.Candidates) != 1 || r.Candidates[0].Similarity != 0.915 || r.Candidates[0].URL != "https://danbooru.donmai.us/posts/42" {
		t.Fatal(r)
	}
}
func TestLensBothProvidersAndUpload(t *testing.T) {
	for _, provider := range []string{"serpapi", "searchapi"} {
		t.Run(provider, func(t *testing.T) {
			var uploads atomic.Int32
			s := mockService(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					uploads.Add(1)
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						t.Error(err)
					}
					if r.FormValue("reqtype") != "fileupload" || r.FormValue("time") != "1h" {
						t.Error("upload privacy/expiry fields")
					}
					f, _, err := r.FormFile("fileToUpload")
					if err != nil {
						t.Error(err)
					} else {
						f.Close()
					}
					fmt.Fprint(w, "https://files.example/image.jpg\n")
					return
				}
				parameter := "url"
				if provider == "searchapi" {
					parameter = "image_url"
				}
				if r.URL.Query().Get("engine") != "google_lens" || r.URL.Query().Get("api_key") != "lens-private-key" || r.URL.Query().Get(parameter) != "https://files.example/image.jpg" {
					t.Error("provider query mismatch")
				}
				fmt.Fprint(w, `{"exact_matches":[{"title":"Exact Coser","link":"https://x.com/exact"}],"visual_matches":[{"title":"Visual Coser","link":"https://x.com/visual"}]}`)
			})
			o := Options{LensKey: "lens-private-key", LensProvider: provider}
			r := s.Lens(context.Background(), Request{ImageURL: "https://files.example/image.jpg"}, o)
			if r.Degraded || len(r.Candidates) != 2 || !r.Candidates[0].Exact || r.Candidates[1].Exact || uploads.Load() != 0 {
				t.Fatal(r, uploads.Load())
			}
			o.TempUpload = true
			r = s.Lens(context.Background(), Request{Image: []byte("img")}, o)
			if r.Degraded || uploads.Load() != 1 {
				t.Fatal(r, uploads.Load())
			}
			o.TempUpload = false
			r = s.Lens(context.Background(), Request{Image: []byte("img")}, o)
			if !r.Degraded || !strings.Contains(r.Note, "HTTPS") {
				t.Fatal(r)
			}
		})
	}
}
func TestAllEngineFailuresDegradedAndSecretSafe(t *testing.T) {
	for _, status := range []int{403, 429, 500} {
		for _, name := range []string{"saucenao", "tracemoe", "iqdb", "lens_api"} {
			t.Run(fmt.Sprintf("%s/%d", name, status), func(t *testing.T) {
				s := mockService(t, func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(status)
					fmt.Fprint(w, "private-response-secret")
				})
				r := s.Search(context.Background(), name, Request{Image: []byte("img"), ImageURL: "https://example.com/a.jpg"}, Options{LensKey: "lens-secret", SauceKey: "sauce-secret"})
				if !r.Degraded || strings.Contains(r.Note, "secret") {
					t.Fatal(r)
				}
			})
		}
	}
	s := mockService(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		<-r.Context().Done()
	})
	s.Timeout = 20 * time.Millisecond
	r := s.SauceNAO(context.Background(), Request{Image: []byte("img")}, Options{})
	if !r.Degraded {
		t.Fatal(r)
	}
}
func TestConnectivityNeverSendsSecrets(t *testing.T) {
	var count atomic.Int32
	s := mockService(t, func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.Method != "HEAD" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
			t.Error("connectivity sent credentials or search")
		}
		w.WriteHeader(403)
	})
	o := Options{SauceKey: "sauce-test-secret", LensKey: "lens-test-secret", ProxyURL: ""}
	result := s.Connectivity(context.Background(), []string{"saucenao", "tracemoe", "iqdb", "lens_api"}, o)
	if count.Load() != 4 || !strings.Contains(result, "HTTP 403") {
		t.Fatal(result)
	}
	for _, secret := range []string{o.SauceKey, o.LensKey} {
		if strings.Contains(result, secret) {
			t.Fatal("leak")
		}
	}
	o.ProxyURL = "ftp://proxy-user:proxy-password@127.0.0.1:1"
	result = s.Connectivity(context.Background(), []string{"saucenao"}, o)
	if strings.Contains(result, "proxy-password") {
		t.Fatal(result)
	}
}
func TestConnectivityReportsRedirectAsReachableWithoutFollowing(t *testing.T) {
	for _, status := range []int{301, 302} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			s := mockService(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "HEAD" || r.URL.Path != "/" {
					t.Error("redirect followed or unexpected method", r.Method, r.URL.Path)
				}
				w.Header().Set("Location", "/redirect-target?api_key=should-not-be-shown")
				w.WriteHeader(status)
			})
			result := s.Connectivity(context.Background(), []string{"saucenao"}, Options{})
			if calls.Load() != 1 || !strings.Contains(result, fmt.Sprintf("网络可达（HTTP %d）", status)) || strings.Contains(result, "网络失败") || strings.Contains(result, "should-not-be-shown") {
				t.Fatal(result, calls.Load())
			}
		})
	}
}
func TestProxySchemesAndValidation(t *testing.T) {
	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		c, err := NewClient(scheme+"://user:private-password@localhost:7890", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		proxy, err := c.Transport.(*http.Transport).Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: "example.com"}})
		if err != nil || proxy.Host != "localhost:7890" {
			t.Fatal(proxy, err)
		}
		if scheme == "socks5h" && proxy.Scheme != "socks5" {
			t.Fatal(proxy)
		}
		c.CloseIdleConnections()
	}
	for _, proxy := range []string{"ftp://user:password@host", "http://host/?key=secret", "://bad"} {
		_, err := NewClient(proxy, time.Second)
		if err == nil || strings.Contains(err.Error(), "password") {
			t.Fatal(err)
		}
	}
}
func TestProxyUsedBySearchAndConnectivity(t *testing.T) {
	var count atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.URL.Host != "mock-upstream.invalid" {
			t.Error(r.URL.Host)
		}
		if r.Method != "HEAD" {
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		}
	}))
	defer proxy.Close()
	s := NewService()
	s.Endpoints.SauceNAO = "http://mock-upstream.invalid/search.php"
	o := Options{ProxyURL: proxy.URL}
	if r := s.SauceNAO(context.Background(), Request{Image: []byte("img")}, o); r.Degraded {
		t.Fatal(r)
	}
	s.Connectivity(context.Background(), []string{"saucenao"}, o)
	if count.Load() != 2 {
		t.Fatal(count.Load())
	}
}
