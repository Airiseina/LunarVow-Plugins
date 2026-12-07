package external

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var bearer = regexp.MustCompile(`(?i)Bearer\s+[^\s"']+`)

type ringState struct {
	sync.Mutex
	lines   []string
	secrets map[string]bool
}
type RingLogHandler struct {
	next  slog.Handler
	state *ringState
	attrs []slog.Attr
	group string
}

func NewRingLogHandler(next slog.Handler) *RingLogHandler {
	return &RingLogHandler{next: next, state: &ringState{secrets: map[string]bool{}}}
}
func (h *RingLogHandler) RegisterSecret(v string) {
	if len([]rune(v)) < 4 {
		return
	}
	h.state.Lock()
	h.state.secrets[v] = true
	h.state.Unlock()
}
func (h *RingLogHandler) redact(v string) string {
	keys := make([]string, 0, len(h.state.secrets))
	for s := range h.state.secrets {
		keys = append(keys, s)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, s := range keys {
		v = strings.ReplaceAll(v, s, "***")
	}
	return bearer.ReplaceAllString(v, "Bearer ***")
}
func (h *RingLogHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= slog.LevelInfo || h.next != nil && h.next.Enabled(ctx, l)
}
func (h *RingLogHandler) WithAttrs(a []slog.Attr) slog.Handler {
	v := *h
	v.attrs = append(append([]slog.Attr{}, h.attrs...), a...)
	return &v
}
func (h *RingLogHandler) WithGroup(g string) slog.Handler {
	v := *h
	v.group = h.group + g + "."
	return &v
}
func (h *RingLogHandler) Handle(ctx context.Context, r slog.Record) error {
	h.state.Lock()
	clean := slog.NewRecord(r.Time, r.Level, h.redact(r.Message), r.PC)
	line := r.Time.Format("15:04:05") + " " + r.Level.String() + " " + clean.Message
	add := func(a slog.Attr) {
		v := h.redact(fmt.Sprint(a.Value.Resolve().Any()))
		clean.AddAttrs(slog.String(h.group+a.Key, v))
		line += " " + h.group + a.Key + "=" + v
	}
	for _, a := range h.attrs {
		add(a)
	}
	r.Attrs(func(a slog.Attr) bool { add(a); return true })
	if r.Level >= slog.LevelInfo {
		runes := []rune(line)
		if len(runes) > 300 {
			line = string(runes[:300])
		}
		h.state.lines = append(h.state.lines, line)
		if len(h.state.lines) > 15 {
			h.state.lines = h.state.lines[len(h.state.lines)-15:]
		}
	}
	h.state.Unlock()
	if h.next != nil && h.next.Enabled(ctx, r.Level) {
		return h.next.Handle(ctx, clean)
	}
	return nil
}
func (h *RingLogHandler) Snapshot() []string {
	h.state.Lock()
	defer h.state.Unlock()
	return append([]string{}, h.state.lines...)
}
