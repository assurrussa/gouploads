package filerepo

import (
	"fmt"

	pgsql "github.com/assurrussa/outbox/backends/pgsql/storage"

	"github.com/assurrussa/gouploads/internal/uploadtables"
)

//go:generate options-gen -out-filename=repo_options.gen.go -from-struct=Options
type Options struct {
	pgsql      pgsql.Client    `option:"mandatory" validate:"required"`
	trxManager pgsql.TxManager `option:"mandatory" validate:"required"`
}

type Repo struct {
	tables   uploadtables.PostgresNames
	external *hostDatabase
	Options
}

func Must(opts Options) *Repo {
	repo, err := New(opts)
	if err != nil {
		panic(fmt.Errorf("fatal user repo: %w", err))
	}

	return repo
}

func New(opts Options) (*Repo, error) {
	return NewWithPostgresTables(opts, uploadtables.PostgresNames{})
}

func NewWithPostgresTables(opts Options, names uploadtables.PostgresNames) (*Repo, error) {
	if err := opts.Validate(); err != nil {
		return nil, fmt.Errorf("validate options: %w", err)
	}

	resolved, err := uploadtables.ResolvePostgres(names)
	if err != nil {
		return nil, err
	}
	return &Repo{Options: opts, tables: resolved}, nil
}
