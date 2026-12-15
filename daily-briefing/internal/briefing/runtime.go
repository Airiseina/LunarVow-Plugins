package briefing

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	external "github.com/Airiseina/LunarVow/sdk/external"
	builtin "github.com/Airiseina/local-plugins/daily-briefing/sources"
)

type Environment struct {
	AutoSchedule                                                                                                           bool
	ID, Base, Token, Mode, Bearer, Host, Port, LLMBase, LLMKey, Model, SearchURL, SearchKey, SearchProvider, MockSourceURL string
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func LoadEnvironment(hot bool) Environment {
	id := "daily-briefing"
	port := "8090"
	if hot {
		id = "hot-briefing"
		port = "8091"
	}
	return Environment{AutoSchedule: strings.EqualFold(os.Getenv("PLUGIN_AUTO_SCHEDULE"), "true"), ID: env("LUNARVOW_PLUGIN_ID", id), Base: os.Getenv("LUNARVOW_BASE_URL"), Token: os.Getenv("LUNARVOW_PLUGIN_TOKEN"), Mode: env("PLUGIN_MODE", "http"), Bearer: os.Getenv("PLUGIN_SERVER_BEARER_TOKEN"), Host: env("PLUGIN_SERVER_HOST", "0.0.0.0"), Port: env("PLUGIN_SERVER_PORT", port), LLMBase: os.Getenv("LLM_BASE_URL"), LLMKey: os.Getenv("LLM_API_KEY"), Model: os.Getenv("LLM_MODEL"), SearchURL: os.Getenv("SEARCH_API_URL"), SearchKey: os.Getenv("SEARCH_API_KEY"), SearchProvider: env("SEARCH_PROVIDER", "brave"), MockSourceURL: ""}
}

type App struct {
	Registry *builtin.Registry
	netMu    sync.Mutex
	networks map[string]*http.Client

	Hot      bool
	Env      Environment
	State    *State
	Pool     Pool
	Web      *http.Client
	Client   *external.Client
	Logs     *external.RingLogHandler
	Log      *slog.Logger
	Runner   *external.Runner
	changed  chan struct{}
	ctx      context.Context
	mu       sync.Mutex
	busy     bool
	stopping bool
	wg       sync.WaitGroup
}

func registerConfigSecrets(logs *external.RingLogHandler, cfg Config) {
	for _, secret := range []string{cfg.LLMAPIKey, cfg.SearchAPIKey, cfg.ProductHuntToken, cfg.WeiboCookie, cfg.XAuthToken, cfg.XCT0, cfg.HTTPProxy, cfg.OverseasProxy, cfg.XProxy} {
		logs.RegisterSecret(secret)
		if u, err := url.Parse(secret); err == nil && u.User != nil {
			password, _ := u.User.Password()
			logs.RegisterSecret(password)
		}
	}
}

func NewApp(ctx context.Context, hot bool, e Environment, dir string, p Pool) (*App, error) {
	cfg := Defaults(hot)
	cfg.SearchAPIURL = e.SearchURL
	cfg.SearchAPIKey = e.SearchKey
	if e.SearchProvider != "" {
		cfg.SearchProvider = e.SearchProvider
	}
	if _, er := DecodeConfig(cfg, nil, hot); er != nil {
		return nil, er
	}
	s, er := OpenState(filepath.Join(dir, "business.json"), cfg)
	if er != nil {
		return nil, er
	}
	if _, er = DecodeConfig(s.Snapshot().Config, map[string]any{}, hot); er != nil {
		return nil, errors.New("已保存配置无效")
	}
	web, er := HTTPClient(os.Getenv("BRIEFING_HTTP_PROXY"), os.Getenv("NO_PROXY"))
	if er != nil {
		return nil, er
	}
	bot, er := HTTPClient(os.Getenv("LUNARVOW_HTTP_PROXY"), os.Getenv("NO_PROXY"))
	if er != nil {
		return nil, er
	}
	// Digest may spend 180 seconds in the host model. Public-source clients keep
	// their shorter budgets; only the host client needs the extended deadline.
	bot.Timeout = 190 * time.Second
	bot.Transport.(*http.Transport).ResponseHeaderTimeout = 190 * time.Second
	logs := external.NewRingLogHandler(slog.NewTextHandler(os.Stderr, nil))
	registerConfigSecrets(logs, s.Snapshot().Config)
	for _, key := range []string{e.LLMKey, e.SearchKey, e.Bearer, e.Token, os.Getenv("TWITTER_AUTH_TOKEN")} {
		logs.RegisterSecret(key)
	}
	for _, k := range []string{"BRIEFING_HTTP_PROXY", "LUNARVOW_HTTP_PROXY", "RSSHUB_PROXY_URI"} {
		v := os.Getenv(k)
		logs.RegisterSecret(v)
		if u, err := url.Parse(v); err == nil && u.User != nil {
			password, _ := u.User.Password()
			logs.RegisterSecret(password)
		}
	}
	a := &App{Registry: builtin.NewRegistry(), networks: map[string]*http.Client{}, Hot: hot, Env: e, State: s, Pool: p, Web: web, Client: external.New(e.Base, e.ID, e.Token, external.WithHTTPClient(bot)), Logs: logs, Log: slog.New(logs), changed: make(chan struct{}, 1), ctx: ctx}
	if er = os.MkdirAll(dir, 0700); er != nil {
		return nil, errors.New("状态目录不可用")
	}
	passive := e.Mode == "http" && !e.AutoSchedule
	manifest := Manifest(e.ID, cfg, hot)
	if passive {
		for _, key := range []string{"llm_model", "llm_api_key", "schedule_times"} {
			delete(manifest.ConfigSchema, key)
		}
	}
	a.Runner = &external.Runner{Client: a.Client, Log: logs, StateFile: filepath.Join(dir, "commands.json"), BearerToken: e.Bearer, Manifest: manifest, OnConfigChange: a.Apply, HandleCommand: a.Command, HandlePull: a.HandlePull, OnSync: func(ctx context.Context, _ external.Sync) {
		if e.Token != "" {
			if er := a.Reconcile(ctx); er != nil {
				a.Log.Warn("送达回执暂不可用")
			}
		}
	}}
	return a, nil
}
func (a *App) Apply(v external.Sync) {
	d := a.State.Snapshot()
	if v.ConfigVersion < d.Version {
		return
	}
	next, er := DecodeConfig(d.Config, v.ConfigValues, a.Hot)
	if er != nil {
		a.Log.Warn("忽略无效配置，保留上一份快照", "原因", er.Error())
		next = d.Config
	}
	registerConfigSecrets(a.Logs, next)
	if e := a.State.edit(func(d *Disk) { d.Config = next; d.Enabled = v.Enabled; d.Version = v.ConfigVersion }); e != nil {
		a.Log.Error("配置保存失败")
		return
	}
	select {
	case a.changed <- struct{}{}:
	default:
	}
}
func (a *App) Reconcile(ctx context.Context) error {
	runs, e := a.Client.Runs(ctx)
	if e != nil {
		return errors.New("回执核对失败")
	}
	return a.State.Reconcile(runs, time.Now())
}
func (a *App) Execute(ctx context.Context, key, kind string, dry bool, output string) (string, error) {
	cfg := a.State.Snapshot().Config
	if !dry {
		if a.Env.Token == "" {
			return "", errors.New("缺少插件 Token")
		}
		if !a.State.Snapshot().Enabled {
			return "", errors.New("插件已停用")
		}
		if e := a.Reconcile(ctx); e != nil {
			a.Log.Warn("运行前回执核对暂不可用")
		}
	}
	p, fps, e := a.Generate(ctx, cfg, key, kind)
	if e != nil {
		return "", e
	}
	if output != "" {
		if e = Preview(output, p); e != nil {
			return "", e
		}
	}
	if dry {
		return fmt.Sprintf("预览完成，共 %d 条", p.ItemCount), nil
	}
	if !a.State.Snapshot().Enabled {
		return "", errors.New("插件已停用，跳过推送")
	}
	result, e := a.Client.Push(ctx, p)
	if e != nil {
		return "", errors.New("简报推送未受理")
	}
	if e = a.State.Track(result.RunID, fps, time.Now()); e != nil {
		return "", e
	}
	a.Log.Info("简报已受理", "run_id", result.RunID, "items", p.ItemCount)
	return fmt.Sprintf("已受理 %d 条，run_id=%d", p.ItemCount, result.RunID), nil
}
func (a *App) start(key, kind string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopping {
		return errors.New("插件正在停止")
	}
	if a.busy {
		return errors.New("当前已有简报任务正在运行")
	}
	if a.Env.Token == "" {
		return errors.New("缺少插件 Token")
	}
	if !a.State.Snapshot().Enabled {
		return errors.New("插件已停用")
	}
	a.busy = true
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() { a.mu.Lock(); a.busy = false; a.mu.Unlock() }()
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
		defer cancel()
		if _, e := a.Execute(ctx, key, kind, false, ""); e != nil {
			a.Log.Warn("简报任务未完成", "原因", e.Error())
		}
	}()
	return nil
}
func (a *App) Command(ctx context.Context, c external.Command) (string, error) {
	switch c.ActionID {
	case "run_now":
		var payload struct {
			TriggerKind string `json:"trigger_kind"`
			Slot        string `json:"slot"`
		}
		if len(c.Payload) > 0 && json.Unmarshal(c.Payload, &payload) != nil {
			return "", errors.New("run_now 参数必须为 JSON 对象")
		}
		kind := payload.TriggerKind
		if kind == "" {
			kind = "manual"
		}
		key := a.Env.ID + ":manual:" + rand.Text()
		if kind == "scheduled" {
			slot, err := time.ParseInLocation("2006-01-02 15:04", payload.Slot, Beijing)
			if err != nil || slot.Format("2006-01-02 15:04") != payload.Slot {
				return "", errors.New("定时 run_now 需要 slot，格式为 YYYY-MM-DD HH:MM（北京时间）")
			}
			key = a.Env.ID + ":scheduled:" + payload.Slot
		} else if kind != "manual" {
			return "", errors.New("trigger_kind 必须为 manual 或 scheduled")
		}
		if e := a.start(key, kind); e != nil {
			return "", e
		}
		return "已受理后台生成并推送，请稍后在推送历史查看结果", nil
	case "reconcile_now":
		if e := a.Reconcile(ctx); e != nil {
			return "", e
		}
		return "已核对送达", nil
	case "test_sources":
		return a.TestSources(ctx), nil
	}
	return "", errors.New("未知动作")
}
func (a *App) schedule(ctx context.Context) {
	next := NextTime(time.Now(), a.State.Snapshot().Config.ScheduleTimes)
	for {
		timer := time.NewTimer(max(time.Until(next), 0))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-a.changed:
			timer.Stop()
			next = NextTime(time.Now(), a.State.Snapshot().Config.ScheduleTimes)
		case <-timer.C:
			if time.Since(next) <= 10*time.Minute && a.State.Snapshot().Enabled {
				key := a.Env.ID + ":" + next.In(Beijing).Format("2006-01-02:15:04")
				if e := a.start(key, "scheduled"); e != nil {
					a.Log.Info("跳过本次定时简报", "原因", e.Error())
				}
			}
			next = NextTime(time.Now(), a.State.Snapshot().Config.ScheduleTimes)
		}
	}
}
func (a *App) Serve(ctx context.Context) error {
	if a.Env.Mode != "pull" && a.Env.Mode != "http" {
		return errors.New("PLUGIN_MODE 必须为 pull 或 http")
	}
	if a.Env.Mode == "pull" && (a.Env.Token == "" || !ValidURL(a.Env.Base)) {
		return errors.New("pull 模式需要有效 Bot 地址和插件 Token")
	}
	runCtx, cancel := context.WithCancel(ctx)
	a.ctx = runCtx
	defer cancel()
	errs := make(chan error, 2)
	var loops sync.WaitGroup
	var server *http.Server
	if a.Env.Token != "" && (a.Env.Mode == "pull" || a.Env.AutoSchedule) {
		loops.Add(2)
		go func() {
			defer loops.Done()
			err := a.Runner.Run(runCtx)
			if err != nil {
				err = errors.New("SDK 控制循环停止")
			}
			errs <- err
		}()
		go func() { defer loops.Done(); a.schedule(runCtx) }()
	}
	if a.Env.Mode == "http" {
		server = a.httpServer()
		loops.Add(1)
		go func() {
			defer loops.Done()
			e := server.ListenAndServe()
			if errors.Is(e, http.ErrServerClosed) {
				e = nil
			} else if e != nil {
				e = errors.New("控制面启动失败")
			}
			errs <- e
		}()
	}
	var result error
	select {
	case <-ctx.Done():
	case result = <-errs:
	}
	cancel()
	a.mu.Lock()
	a.stopping = true
	a.mu.Unlock()
	if server != nil {
		stop, done := context.WithTimeout(context.Background(), 12*time.Second)
		_ = server.Shutdown(stop)
		done()
	}
	loops.Wait()
	a.wg.Wait()
	return result
}

func (a *App) httpServer() *http.Server {
	// SDK bounds /pull at 10 minutes and extends /actions/ writes to 310s.
	// A global 20s write deadline would override a valid long-running pull.
	return &http.Server{Addr: a.Env.Host + ":" + a.Env.Port, Handler: a.Runner.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 11 * time.Minute, IdleTimeout: 60 * time.Second}
}
func LoadEnvFile(path string) error {
	if path == "" {
		return nil
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return errors.New("环境文件不可读")
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return errors.New("环境文件格式无效")
		}
		k = strings.TrimSpace(strings.TrimPrefix(k, "export "))
		v = strings.Trim(strings.TrimSpace(v), "\"'")
		if _, exists := os.LookupEnv(k); !exists {
			if os.Setenv(k, v) != nil {
				return errors.New("环境变量无效")
			}
		}
	}
	return nil
}
func Main(hot bool) int {
	return MainWithDefaultConfig(hot, nil)
}

// MainWithDefaultConfig lets a standalone entrypoint supply embedded hot source defaults.
func MainWithDefaultConfig(hot bool, defaultSections []byte) int {
	fs := flag.NewFlagSet("briefing", flag.ContinueOnError)
	once := fs.Bool("once", false, "运行一次")
	dry := fs.Bool("dry-run", false, "仅生成预览，不调用 Bot")
	mock := fs.Bool("mock", false, "使用回环 mock，无外网或密钥")
	scheduled := fs.Bool("scheduled", false, "本次使用定时键")
	config := fs.String("config", DefaultSectionsPath, "本地信源配置")
	envFile := fs.String("env-file", "", "可选环境文件")
	dir := fs.String("data-dir", "data", "业务与 SDK 状态目录")
	output := fs.String("output", "", "预览目录")
	if fs.Parse(os.Args[1:]) != nil {
		return 2
	}
	explicitConfig := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			explicitConfig = true
		}
	})
	if !*mock {
		if e := LoadEnvFile(*envFile); e != nil {
			fmt.Fprintln(os.Stderr, e.Error())
			return 1
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	e := LoadEnvironment(hot)
	var p Pool
	var er error
	var closeMock func()
	if *mock {
		e, p, closeMock = MockEnvironment()
		defer closeMock()
		*once = true
		*dry = true
	} else if hot {
		p, er = ReadPoolWithDefault(*config, explicitConfig, defaultSections)
		if er != nil {
			fmt.Fprintln(os.Stderr, er.Error())
			return 1
		}
	}
	a, er := NewApp(ctx, hot, e, *dir, p)
	if er != nil {
		fmt.Fprintln(os.Stderr, er.Error())
		return 1
	}
	if *mock {
		if err := a.State.edit(func(d *Disk) {
			d.Config = Defaults(hot)
			d.Config.Tech = nil
			d.Config.China = nil
			d.Config.Finance = nil
			d.Config.Media = nil
			d.Config.World = nil
			d.Config.Optional = nil
			d.Config.EnableOfficialAIRSS = false
			for _, section := range p.Sections {
				d.Config.Sources = append(d.Config.Sources, section.Sources...)
			}
		}); err != nil {
			return 1
		}
	}
	if *once {
		kind := "manual"
		key := e.ID + ":manual:" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if *scheduled {
			kind = "scheduled"
			key = e.ID + ":" + time.Now().In(Beijing).Format("2006-01-02:15:04")
		}
		if *dry && *output == "" {
			*output = filepath.Join(*dir, "previews")
		}
		a.mu.Lock()
		a.busy = true
		a.mu.Unlock()
		text, err := a.Execute(ctx, key, kind, *dry, *output)
		if err != nil {
			a.Log.Error("本次执行失败", "原因", err.Error())
			return 1
		}
		a.Log.Info(text)
		return 0
	}
	if *dry {
		a.Log.Error("dry-run 请同时指定 once")
		return 2
	}
	if er = a.Serve(ctx); er != nil {
		a.Log.Error("插件停止", "原因", er.Error())
		return 1
	}
	return 0
}
