package host

import (
	"log/slog"

	"github.com/assurrussa/gouploads/internal/logging"
)

// Logger is the optional structured logging contract for GoUploads.
// A standard *slog.Logger satisfies it directly.
type Logger = logging.Logger

// NewSlogLogger preserves the existing slog adapter API.
// Pass nil for silent logging, or use a *slog.Logger directly.
func NewSlogLogger(sl *slog.Logger) Logger {
	if sl == nil {
		return logging.Discard()
	}
	return sl
}
