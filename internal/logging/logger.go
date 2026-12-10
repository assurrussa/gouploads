// Package logging defines the small structured logging contract used by GoUploads.
package logging

import (
	"context"
	"log/slog"
	"reflect"
)

// Logger accepts standard slog attributes. *slog.Logger implements it directly.
type Logger interface {
	DebugContext(ctx context.Context, message string, args ...any)
	InfoContext(ctx context.Context, message string, args ...any)
	WarnContext(ctx context.Context, message string, args ...any)
	ErrorContext(ctx context.Context, message string, args ...any)
}

func Discard() *slog.Logger { return slog.New(slog.DiscardHandler) }

func Default(log Logger) Logger {
	if log == nil {
		return Discard()
	}
	value := reflect.ValueOf(log)
	if value.Kind() == reflect.Pointer && value.IsNil() {
		return Discard()
	}
	return log
}

func Error(err error) slog.Attr { return slog.Any("error", err) }

func Named(log Logger, name string) Logger {
	return WithAttrs(log, slog.String("name", name))
}

func WithAttrs(log Logger, attrs ...slog.Attr) Logger {
	args := make([]any, len(attrs))
	for i, attr := range attrs {
		args[i] = attr
	}
	log = Default(log)
	if log, ok := log.(*slog.Logger); ok {
		return log.With(args...)
	}
	return scopedLogger{Logger: log, attrs: args}
}

type scopedLogger struct {
	Logger
	attrs []any
}

func (l scopedLogger) args(args []any) []any {
	result := make([]any, 0, len(l.attrs)+len(args))
	return append(append(result, l.attrs...), args...)
}

func (l scopedLogger) DebugContext(ctx context.Context, message string, args ...any) {
	l.Logger.DebugContext(ctx, message, l.args(args)...)
}

func (l scopedLogger) InfoContext(ctx context.Context, message string, args ...any) {
	l.Logger.InfoContext(ctx, message, l.args(args)...)
}

func (l scopedLogger) WarnContext(ctx context.Context, message string, args ...any) {
	l.Logger.WarnContext(ctx, message, l.args(args)...)
}

func (l scopedLogger) ErrorContext(ctx context.Context, message string, args ...any) {
	l.Logger.ErrorContext(ctx, message, l.args(args)...)
}
