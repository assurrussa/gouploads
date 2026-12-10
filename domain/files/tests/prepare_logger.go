//go:build integration

package testshelpers

import (
	"log/slog"
	"testing"
)

func CreateLogger(t *testing.T) *slog.Logger {
	t.Helper()
	return slog.New(slog.NewJSONHandler(t.Output(), nil))
}
