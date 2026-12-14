package external

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"sync"
	"time"
)

type Runner struct {
	Client         *Client
	Manifest       Manifest
	Log            *RingLogHandler
	StateFile      string
	BearerToken    string
	OnConfigChange func(Sync)
	// OnSync runs after every successful registration/heartbeat, outside the runner lock.
	OnSync            func(context.Context, Sync)
	HandleCommand     func(context.Context, Command) (string, error)
	HandlePull        func(context.Context, PullRequest) (PullResponse, error)
	HandleChatTool    func(context.Context, ChatToolRequest) (ChatToolResponse, error)
	HeartbeatInterval time.Duration
	mu                sync.Mutex
	version           int64
	configured        bool
	enabled           bool
}

func (r *Runner) apply(v Sync) {
	if r.configured && v.ConfigVersion < r.version {
		return
	}
	if r.Log != nil {
		var secrets func(map[string]Field, map[string]any)
		secrets = func(schema map[string]Field, values map[string]any) {
			for k, f := range schema {
				if f.Type == "secret" {
					if s, ok := values[k].(string); ok {
						r.Log.RegisterSecret(s)
					}
				}
				if m, ok := values[k].(map[string]any); ok {
					secrets(f.Items, m)
				}
				if items, ok := values[k].([]any); ok {
					for _, item := range items {
						if m, ok := item.(map[string]any); ok {
							secrets(f.Items, m)
						} else if f.ItemType == "secret" {
							if s, ok := item.(string); ok {
								r.Log.RegisterSecret(s)
							}
						}
					}
				}
			}
		}
		secrets(r.Manifest.ConfigSchema, v.ConfigValues)
	}
	changed := !r.configured || r.version != v.ConfigVersion || r.enabled != v.Enabled
	r.version = v.ConfigVersion
	r.enabled = v.Enabled
	r.configured = true
	if r.Client != nil {
		r.Client.remember(v)
	}
	if changed && r.OnConfigChange != nil {
		r.OnConfigChange(v)
	}
}
func (r *Runner) execute(ctx context.Context, cmd Command) (commandResult, error) {
	path := r.StateFile
	if path == "" {
		path = "./.lunarvow-plugin-state.json"
	}
	state, err := loadState(path)
	if err != nil {
		return commandResult{}, err
	}
	key := commandKey(cmd.ID)
	if v, ok := state[key]; ok {
		if v.Origin != "http" {
			v.Acknowledged = false
		}
		state[key] = v
		if err = saveState(path, state); err != nil {
			return v, err
		}
		return v, nil
	}
	if r.HandleCommand == nil {
		return commandResult{}, fmt.Errorf("no command handler")
	}
	// Persist before calling business code so a crash cannot replay its side effects.
	origin, _ := ctx.Value(commandOriginKey{}).(string)
	state[key] = commandResult{State: "failed", Result: "任务执行中断，请创建新命令重试", Origin: origin, Acknowledged: origin == "http"}
	if err = saveState(path, state); err != nil {
		return commandResult{}, err
	}
	text, callErr := r.HandleCommand(ctx, cmd)
	v := commandResult{State: "completed", Result: text, Origin: origin, Acknowledged: origin == "http"}
	if callErr != nil {
		v.State = "failed"
		v.Result = callErr.Error()
	}
	state[key] = v
	if err = saveState(path, state); err != nil {
		return v, err
	}
	return v, nil
}
func wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func backoff(attempt int) time.Duration {
	d := time.Second * time.Duration(1<<min(attempt, 6))
	if d > 60*time.Second {
		d = 60 * time.Second
	}
	return d*3/4 + time.Duration(rand.Int64N(int64(d/4)+1))
}
func (r *Runner) Run(ctx context.Context) error {
	if r.Client == nil {
		return fmt.Errorf("client is required")
	}
	if r.Log != nil {
		r.Log.RegisterSecret(r.Client.token)
	}
	interval := r.HeartbeatInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	registered := false
	attempt := 0
	for ctx.Err() == nil {
		var v Sync
		var err error
		if !registered {
			v, err = r.Client.Register(ctx, r.Manifest)
		} else {
			h := Heartbeat{}
			if r.Log != nil {
				logs := r.Log.Snapshot()
				h.RecentLogs = &logs
			}
			v, err = r.Client.Heartbeat(ctx, h)
		}
		if err == nil {
			r.mu.Lock()
			r.apply(v)
			r.mu.Unlock()
			if r.OnSync != nil {
				r.OnSync(ctx, v)
			}
			r.mu.Lock()
			if r.enabled {
				for _, cmd := range v.PendingCommands {
					_, err = r.execute(ctx, cmd)
					if err != nil {
						break
					}
				}
			}
			// Existing receipts must still be acknowledged while business execution is disabled.
			if err == nil {
				err = r.flushReceiptsLocked(ctx)
				if err != nil && !retryableReceiptError(err) {
					r.mu.Unlock()
					return err
				}
			}
			r.mu.Unlock()
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if !wait(ctx, backoff(attempt)) {
				return nil
			}
			attempt++
			continue
		}
		first := !registered
		registered = true
		attempt = 0
		if first {
			continue
		}
		if !wait(ctx, interval) {
			return nil
		}
	}
	return nil
}

func (r *Runner) flushReceipts(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.flushReceiptsLocked(ctx)
}

func (r *Runner) flushReceiptsLocked(ctx context.Context) error {
	path := r.StateFile
	if path == "" {
		path = "./.lunarvow-plugin-state.json"
	}
	state, err := loadState(path)
	if err != nil {
		return err
	}
	for key, v := range state {
		if v.Acknowledged {
			continue
		}
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil {
			return err
		}
		if err = r.Client.FinishCommand(ctx, id, v.State, v.Result); err != nil {
			var api *APIError
			if !errors.As(err, &api) || api.StatusCode != 400 && api.StatusCode != 404 {
				return err
			}
		}
		v.Acknowledged = true
		state[key] = v
		if err = saveState(path, state); err != nil {
			return err
		}
	}
	return nil
}

func retryableReceiptError(err error) bool {
	var api *APIError
	return !errors.As(err, &api) || api.StatusCode == 429 || api.StatusCode >= 500
}
