package host

import (
	"github.com/assurrussa/godi"

	uploadgodi "github.com/assurrussa/gouploads/di"
)

func BootstrapDependencies() godi.Dependencies {
	return uploadgodi.ModuleBootstrap()
}

// BootstrapDependenciesWithLogger wires the DI module with a host logger.
// Omit the logger by using BootstrapDependencies.
func BootstrapDependenciesWithLogger(log Logger) godi.Dependencies {
	return uploadgodi.ModuleBootstrapWithLogger(log)
}
