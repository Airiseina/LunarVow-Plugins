package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/Airiseina/LunarVow/sdk/external"
	"github.com/Airiseina/local-plugins/fish-chicken/engines"
)

var Version = "1.0.0"

type App struct {
	config  *ConfigStore
	store   *Store
	queue   *Queue
	service *engines.Service
	log     *external.RingLogHandler
	now     func() time.Time
}

func NewApp(dir string, log *external.RingLogHandler) (*App, error) {
	store, err := NewStore(dir)
	if err != nil {
		return nil, err
	}
	a := &App{NewConfigStore(), store, NewQueue(), engines.NewService(), log, time.Now}
	a.registerSecrets(a.config.Snapshot())
	return a, nil
}
func (a *App) registerSecrets(c Config) {
	if a.log == nil {
		return
	}
	for _, key := range []string{c.SauceKey, c.LensKey, c.ProxyURL} {
		a.log.RegisterSecret(key)
	}
	if u, err := url.Parse(c.ProxyURL); err == nil && u.User != nil {
		a.log.RegisterSecret(u.User.Username())
		password, _ := u.User.Password()
		a.log.RegisterSecret(password)
		a.log.RegisterSecret(url.QueryEscape(password))
		a.log.RegisterSecret(url.PathEscape(password))
	}
}
func (a *App) sync(_ context.Context, v external.Sync) {
	a.config.Apply(v.ConfigValues)
	a.registerSecrets(a.config.Snapshot())
}
func engineOptions(c Config) engines.Options {
	return engines.Options{ProxyURL: c.ProxyURL, SauceKey: c.SauceKey, LensKey: c.LensKey, LensProvider: c.LensProvider, TempUpload: c.TempUpload, TraceMin: c.TraceMin}
}
func (a *App) Runner(token string) *external.Runner {
	r := &external.Runner{Manifest: external.Manifest{PluginID: "fish-chicken", Name: "鱼鱼找鸡", Version: Version, Description: "以图搜图查出处与账号", Mode: "http", Capabilities: []string{external.CapChatTool}, ConfigSchema: configSchema(), ChatTriggers: []external.ChatTrigger{{ID: "find_chicken", Aliases: []string{"#这是什么鸡", "#这是哪只鸡"}, RequireImage: true, AllowGroup: true, AllowDM: true, Description: "以图搜图查出处与账号（SauceNAO / trace.moe / IQDB / 可选 Google Lens API）"}}, Actions: []external.Action{{ID: "test_engines", Label: "测试引擎连通性", Description: "检测当前已启用识图引擎与代理的网络连通性"}}}, Log: a.log, BearerToken: token, StateFile: filepath.Join(filepath.Dir(a.store.file), "commands.json"), HandleChatTool: a.Search, OnSync: a.sync}
	r.OnConfigChange = func(v external.Sync) { a.sync(context.Background(), v) }
	r.HandleCommand = func(ctx context.Context, cmd external.Command) (string, error) {
		if cmd.ActionID != "test_engines" {
			return "", errors.New("未知操作")
		}
		c := a.config.Snapshot()
		return a.service.Connectivity(ctx, c.Engines, engineOptions(c)), nil
	}
	return r
}
func (a *App) Search(ctx context.Context, in external.ChatToolRequest) (external.ChatToolResponse, error) {
	start := a.now()
	cfg := a.config.Snapshot()
	finish := func(accounts []Account, notes []string, cached bool) external.ChatToolResponse {
		return Reply(accounts, notes, a.now().Sub(start), cached)
	}
	if in.UserKey == "" || len(in.UserKey) > 256 {
		return finish(nil, []string{"缺少有效用户标识"}, false), nil
	}
	if len(cfg.Engines) == 0 {
		return finish(nil, []string{"尚未启用识图引擎"}, false), nil
	}
	var image []byte
	var err error
	if in.ImageBase64 != "" {
		encoded := in.ImageBase64
		if strings.HasPrefix(encoded, "data:") {
			_, encoded, _ = strings.Cut(encoded, ",")
		}
		if len(encoded) > base64.StdEncoding.EncodedLen(engines.MaxImage) {
			return finish(nil, []string{"图片超过 5 MiB"}, false), nil
		}
		image, err = base64.StdEncoding.DecodeString(encoded)
	} else {
		image, err = engines.FetchImage(ctx, in.ImageURL, engineOptions(cfg))
	}
	if err != nil || len(image) == 0 || len(image) > engines.MaxImage {
		return finish(nil, []string{"原图读取失败，请重发不超过 5 MiB 的图片"}, false), nil
	}
	key := cacheKey(image, cfg.Engines)
	if results, ok := a.store.Get(key, a.now(), cfg); ok {
		return finish(Converge(results, cfg), nil, true), nil
	}
	var result external.ChatToolResponse
	err = a.queue.Do(ctx, in.UserKey, cfg, func() error {
		// Requests already queued for an identical image can reuse the completed search.
		if candidates, ok := a.store.Get(key, a.now(), cfg); ok {
			result = finish(Converge(candidates, cfg), nil, true)
			return nil
		}
		if err := a.store.Consume(in.UserKey, a.now(), cfg); err != nil {
			return err
		}
		candidates := []engines.Candidate{}
		notes := []string{}
		degraded := false
		for _, name := range cfg.Engines {
			if ctx.Err() != nil {
				degraded = true
				notes = append(notes, "查询已取消或超时")
				break
			}
			r := a.service.Search(ctx, name, engines.Request{Image: image, ImageURL: in.ImageURL}, engineOptions(cfg))
			candidates = append(candidates, r.Candidates...)
			if r.Degraded {
				degraded = true
				notes = append(notes, name+"："+r.Note)
			}
		}
		if !degraded {
			if err := a.store.Put(key, candidates, a.now(), cfg); err != nil {
				notes = append(notes, "缓存保存失败")
			}
		}
		result = finish(Converge(candidates, cfg), notes, false)
		return nil
	})
	if err != nil {
		note := err.Error()
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			note = "查询已取消或超时"
		} else if !strings.Contains(note, "配额") && !strings.Contains(note, "查询") {
			note = "状态保存失败，请稍后再试"
		}
		return finish(nil, []string{note}, false), nil
	}
	return result, nil
}
func envFallback(keys ...string) string {
	for _, key := range keys {
		if v := os.Getenv(key); v != "" {
			return v
		}
	}
	return ""
}
func main() {
	// Leave headroom for base64 decoding and multipart uploads of a 5 MiB image.
	debug.SetMemoryLimit(64 << 20)
	dir := envFallback("PLUGIN_DATA_DIR", "DATA_DIR")
	if dir == "" {
		dir = "./data"
	}
	flag.StringVar(&dir, "data-dir", dir, "插件状态目录")
	flag.Parse()
	ring := external.NewRingLogHandler(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(slog.New(ring))
	a, err := NewApp(dir, ring)
	if err != nil {
		slog.Error("插件状态初始化失败")
		os.Exit(1)
	}
	host := envFallback("PLUGIN_SERVER_HOST", "HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	port := envFallback("PLUGIN_SERVER_PORT", "PORT")
	if port == "" {
		port = "8090"
	}
	r := a.Runner(envFallback("PLUGIN_SERVER_BEARER_TOKEN", "BEARER_TOKEN"))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{Addr: net.JoinHostPort(host, port), Handler: r.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 195 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10, BaseContext: func(net.Listener) context.Context { return ctx }}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
		}
	}()
	slog.Info("鱼鱼找鸡 HTTP 服务启动")
	if err = server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("HTTP 服务启动失败")
		os.Exit(1)
	}
	<-shutdownDone
}
