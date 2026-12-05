package tint

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
)

func NewConsoleHandler(out io.Writer, opts *Options) slog.Handler {
	h := &ConsoleHandler{out: out, mu: &sync.Mutex{}}
	if opts != nil {
		h.opts = *opts
	}
	if h.opts.Level == nil {
		h.opts.Level = slog.LevelInfo
	}
	return h
}

type ConsoleHandler struct {
	opts Options
	mu   *sync.Mutex
	out  io.Writer
}

func (h *ConsoleHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= h.opts.Level.Level()
}

// Handle prints the message alone.  A warning is prefixed with "warning: " so
// it does not read like an info line.  An error is printed as it is: the
// command fails with it, and it often starts with "error at".
func (h *ConsoleHandler) Handle(ctx context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	msg := r.Message
	if r.Level >= slog.LevelWarn && r.Level < slog.LevelError {
		msg = "warning: " + msg
	}
	_, err := fmt.Fprintln(h.out, msg)
	return err
}

func (h *ConsoleHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return h
}

func (h *ConsoleHandler) WithGroup(name string) slog.Handler {
	return h
}
