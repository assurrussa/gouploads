#!/bin/sh
set -eu

export GOWORK=off
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT HUP INT TERM
mkdir "$scratch/consumer"
cp "$root/reference/optionalbackendconsumer/probe.go.txt" "$scratch/consumer/probe_test.go"
# Exercise the runtime allowlist, not only the test allowlist.
printf 'package backendconsumer\n\nimport _ "github.com/assurrussa/gouploads/backends/sqluploads"\n' > "$scratch/consumer/public.go"

cd "$root"
go run ./cmd/importpolicy --repo-root "$scratch" --consumers consumer
printf 'package backendconsumer\n\nimport _ "github.com/assurrussa/gouploads/backends/sqlfiles"\n' > "$scratch/consumer/unsupported.go"
if go run ./cmd/importpolicy --repo-root "$scratch" --consumers consumer > "$scratch/policy.log" 2>&1; then
    echo "importpolicy accepted a backend implementation package" >&2
    exit 1
fi
grep -F 'consumer/unsupported.go -> github.com/assurrussa/gouploads/backends/sqlfiles' "$scratch/policy.log"
rm "$scratch/consumer/unsupported.go"

cd "$scratch/consumer"
go mod init example.com/gouploads-sql-consumer
go mod edit -require=github.com/assurrussa/gouploads/backends@v0.0.0
go mod edit -require=modernc.org/sqlite@v1.62.0
go mod edit "-replace=github.com/assurrussa/gouploads/backends=$root/backends"
go mod edit "-replace=github.com/assurrussa/gouploads=$root"
go mod tidy
go test -count=1 ./...
