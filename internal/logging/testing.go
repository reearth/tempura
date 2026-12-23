package logging

import (
	"io"
	"log/slog"
)

// NewNullLogger returns a logger that discards all output.
// This is useful for testing.
func NewNullLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
