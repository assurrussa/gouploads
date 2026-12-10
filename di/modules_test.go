package di //nolint:testpackage // Exercise the private DI logger slot.

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/assurrussa/godi"
	"github.com/stretchr/testify/require"
)

func TestBootstrapLoggerIsOptional(t *testing.T) {
	t.Parallel()

	defaultContainer, err := godi.NewContainer(godi.WithDependencies(ModuleBootstrap()))
	require.NoError(t, err)
	require.NoError(t, defaultContainer.Invoke(func(log componentLogger) {
		log.InfoContext(t.Context(), "discarded")
	}))

	var logs bytes.Buffer
	custom := slog.New(slog.NewJSONHandler(&logs, nil))
	customContainer, err := godi.NewContainer(godi.WithDependencies(ModuleBootstrapWithLogger(custom)))
	require.NoError(t, err)
	require.NoError(t, customContainer.Invoke(func(log componentLogger) {
		log.InfoContext(t.Context(), "received by host")
	}))
	require.Contains(t, logs.String(), "received by host")
}
