package logging

import (
	"context"
	"io"
	"log"
	"log/slog"

	"github.com/hashicorp/go-hclog"
)

// HclogAdapter adapts slog.Logger to hclog.Logger interface.
// This is needed for hashicorp/go-plugin which requires hclog.Logger.
type HclogAdapter struct {
	logger *slog.Logger
	name   string
	level  hclog.Level
}

func NewHclogAdapter(logger *slog.Logger) hclog.Logger {
	return &HclogAdapter{
		logger: logger,
		name:   "",
		level:  slogToHclogLevel(logger),
	}
}

// slogToHclogLevel derives the hclog level from the logger's enabled level so the
// Is* predicates match what it actually emits.
func slogToHclogLevel(logger *slog.Logger) hclog.Level {
	ctx := context.Background()
	switch {
	case logger.Enabled(ctx, slog.LevelDebug):
		return hclog.Debug
	case logger.Enabled(ctx, slog.LevelInfo):
		return hclog.Info
	case logger.Enabled(ctx, slog.LevelWarn):
		return hclog.Warn
	default:
		return hclog.Error
	}
}

func (h *HclogAdapter) Log(level hclog.Level, msg string, args ...any) {
	switch level {
	case hclog.Off:
		return
	case hclog.Trace, hclog.Debug:
		h.logger.Debug(msg, args...)
	case hclog.Info, hclog.NoLevel:
		h.logger.Info(msg, args...)
	case hclog.Warn:
		h.logger.Warn(msg, args...)
	case hclog.Error:
		h.logger.Error(msg, args...)
	default:
		h.logger.Info(msg, args...)
	}
}

func (h *HclogAdapter) Trace(msg string, args ...any) {
	h.logger.Debug(msg, args...)
}

func (h *HclogAdapter) Debug(msg string, args ...any) {
	h.logger.Debug(msg, args...)
}

func (h *HclogAdapter) Info(msg string, args ...any) {
	h.logger.Info(msg, args...)
}

func (h *HclogAdapter) Warn(msg string, args ...any) {
	h.logger.Warn(msg, args...)
}

func (h *HclogAdapter) Error(msg string, args ...any) {
	h.logger.Error(msg, args...)
}

func (h *HclogAdapter) IsTrace() bool {
	return h.level <= hclog.Trace
}

func (h *HclogAdapter) IsDebug() bool {
	return h.level <= hclog.Debug
}

func (h *HclogAdapter) IsInfo() bool {
	return h.level <= hclog.Info
}

func (h *HclogAdapter) IsWarn() bool {
	return h.level <= hclog.Warn
}

func (h *HclogAdapter) IsError() bool {
	return h.level <= hclog.Error
}

func (h *HclogAdapter) ImpliedArgs() []any {
	return nil
}

func (h *HclogAdapter) With(args ...any) hclog.Logger {
	return &HclogAdapter{
		logger: h.logger.With(args...),
		name:   h.name,
		level:  h.level,
	}
}

func (h *HclogAdapter) Name() string {
	return h.name
}

func (h *HclogAdapter) Named(name string) hclog.Logger {
	newName := name
	if h.name != "" {
		newName = h.name + "." + name
	}
	return &HclogAdapter{
		logger: h.logger.With("logger", newName),
		name:   newName,
		level:  h.level,
	}
}

func (h *HclogAdapter) ResetNamed(name string) hclog.Logger {
	return &HclogAdapter{
		logger: h.logger.With("logger", name),
		name:   name,
		level:  h.level,
	}
}

func (h *HclogAdapter) SetLevel(level hclog.Level) {
	h.level = level
}

func (h *HclogAdapter) GetLevel() hclog.Level {
	return h.level
}

func (h *HclogAdapter) StandardLogger(opts *hclog.StandardLoggerOptions) *log.Logger {
	return log.Default()
}

func (h *HclogAdapter) StandardWriter(opts *hclog.StandardLoggerOptions) io.Writer {
	return io.Discard
}

var _ hclog.Logger = (*HclogAdapter)(nil)
