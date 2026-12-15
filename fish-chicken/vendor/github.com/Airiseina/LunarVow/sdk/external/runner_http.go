package external

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

type commandOriginKey struct{}

// Handler can be mounted at a prefix with http.StripPrefix.
func (r *Runner) Handler() http.Handler {
	if r.Log != nil {
		r.Log.RegisterSecret(r.BearerToken)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.BearerToken != "" && subtle.ConstantTimeCompare([]byte(q.Header.Get("Authorization")), []byte("Bearer "+r.BearerToken)) != 1 {
			runnerError(w, 401, "unauthorized")
			return
		}
		switch {
		case q.Method == "GET" && q.URL.Path == "/manifest":
			_ = json.NewEncoder(w).Encode(r.Manifest)
		case q.Method == "PUT" && q.URL.Path == "/config":
			var v Sync
			if json.NewDecoder(http.MaxBytesReader(w, q.Body, 4<<20)).Decode(&v) != nil {
				runnerError(w, 400, "invalid config")
				return
			}
			r.mu.Lock()
			r.apply(v)
			r.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]bool{"saved": true})
		case q.Method == "POST" && q.URL.Path == "/pull":
			var in PullRequest
			if json.NewDecoder(http.MaxBytesReader(w, q.Body, 4<<20)).Decode(&in) != nil {
				runnerError(w, 400, "invalid pull request")
				return
			}
			r.mu.Lock()
			disabled, handle := r.configured && !r.enabled, r.HandlePull
			r.mu.Unlock()
			if handle == nil {
				runnerError(w, 404, "not found")
				return
			}
			if disabled {
				runnerError(w, 409, "disabled")
				return
			}
			ctx, cancel := context.WithTimeout(q.Context(), 10*time.Minute)
			defer cancel()
			v, err := handle(ctx, in)
			if err != nil {
				runnerError(w, 502, "pull failed")
				return
			}
			raw, err := json.Marshal(v)
			if err != nil || len(raw) > 1<<20 {
				runnerError(w, 502, "pull response exceeds 1 MiB")
				return
			}
			_, _ = w.Write(raw)
		case q.Method == "POST" && strings.HasPrefix(q.URL.Path, "/chat-tools/"):
			triggerID := strings.TrimPrefix(q.URL.Path, "/chat-tools/")
			known := false
			for _, trigger := range r.Manifest.ChatTriggers {
				known = known || trigger.ID == triggerID
			}
			if !known {
				runnerError(w, 404, "not found")
				return
			}
			var in ChatToolRequest
			if json.NewDecoder(http.MaxBytesReader(w, q.Body, 8<<20)).Decode(&in) != nil {
				runnerError(w, 400, "invalid chat tool request")
				return
			}
			r.mu.Lock()
			disabled, handle := r.configured && !r.enabled, r.HandleChatTool
			r.mu.Unlock()
			if handle == nil {
				runnerError(w, 404, "not found")
				return
			}
			if disabled {
				runnerError(w, 409, "disabled")
				return
			}
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(190 * time.Second))
			ctx, cancel := context.WithTimeout(q.Context(), 180*time.Second)
			defer cancel()
			if in.TriggerID == "" {
				in.TriggerID = triggerID
			}
			v, err := handle(ctx, in)
			if err != nil {
				runnerError(w, 502, "chat tool failed")
				return
			}
			raw, err := json.Marshal(v)
			if err != nil || len(raw) > 1<<20 {
				runnerError(w, 502, "chat tool response exceeds 1 MiB")
				return
			}
			_, _ = w.Write(raw)
		case q.Method == "POST" && strings.HasPrefix(q.URL.Path, "/actions/"):
			var in struct {
				ID      int64           `json:"command_id"`
				Payload json.RawMessage `json:"payload"`
			}
			if json.NewDecoder(http.MaxBytesReader(w, q.Body, 4<<20)).Decode(&in) != nil || in.ID <= 0 {
				runnerError(w, 400, "invalid command")
				return
			}
			action := strings.TrimPrefix(q.URL.Path, "/actions/")
			known := false
			for _, a := range r.Manifest.Actions {
				known = known || a.ID == action
			}
			if !known {
				runnerError(w, 404, "not found")
				return
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.configured && !r.enabled {
				runnerError(w, 409, "disabled")
				return
			}
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(310 * time.Second))
			ctx, cancel := context.WithTimeout(q.Context(), 5*time.Minute)
			defer cancel()
			v, err := r.execute(context.WithValue(ctx, commandOriginKey{}, "http"), Command{ID: in.ID, ActionID: action, Payload: in.Payload})
			if err != nil {
				runnerError(w, 500, "command state unavailable")
				return
			}
			_ = json.NewEncoder(w).Encode(v)
		default:
			runnerError(w, 404, "not found")
		}
	})
}

func runnerError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
