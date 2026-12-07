package filerepo

import (
	"context"
	"errors"

	pg "github.com/assurrussa/outbox/backends/pgsql/storage"
	"github.com/georgysavva/scany/v2/sqlscan"

	"github.com/assurrussa/gouploads/internal/uploadsql"
	"github.com/assurrussa/gouploads/internal/uploadtables"
)

type scanRow interface{ Scan(dest ...any) error }

type hostDatabase struct {
	reader uploadsql.SQLReader
	run    uploadsql.SQLTransaction
}
type hostTransactionKey struct{ owner *hostDatabase }

// NewWithHostDatabase reuses the PostgreSQL file schema and queries.
func NewWithHostDatabase(
	reader uploadsql.SQLReader, runner uploadsql.SQLTransaction, names uploadtables.PostgresNames,
) (*Repo, error) {
	if reader == nil || runner == nil {
		return nil, errors.New("PostgreSQL files require host database and transaction")
	}
	resolved, err := uploadtables.ResolvePostgres(names)
	if err != nil {
		return nil, err
	}
	return &Repo{tables: resolved, external: &hostDatabase{reader: reader, run: runner}}, nil
}

func (r *Repo) transaction(ctx context.Context, f func(context.Context) error) error {
	if r.external == nil {
		return r.trxManager.RunInTx(ctx, f)
	}
	key := hostTransactionKey{r.external}
	if ctx.Value(key) != nil {
		return f(ctx)
	}
	return r.external.run(ctx, func(ctx context.Context, exec uploadsql.SQLExecutor) error {
		if exec == nil {
			return errors.New("PostgreSQL files require an active writer")
		}
		return f(context.WithValue(ctx, key, exec))
	})
}

func (r *Repo) read(ctx context.Context) (uploadsql.SQLExecutor, error) {
	if exec, ok := ctx.Value(hostTransactionKey{r.external}).(uploadsql.SQLExecutor); ok {
		return exec, nil
	}
	exec, err := r.external.reader(ctx)
	if err == nil && exec == nil {
		return nil, errors.New("PostgreSQL files require a host reader")
	}
	return exec, err
}

func (r *Repo) write(ctx context.Context) (uploadsql.SQLExecutor, error) {
	if exec, ok := ctx.Value(hostTransactionKey{r.external}).(uploadsql.SQLExecutor); ok {
		return exec, nil
	}
	return nil, errors.New("PostgreSQL files require an active writer")
}

func (r *Repo) row(ctx context.Context, op, query string, args ...any) scanRow {
	if r.external == nil {
		return r.pgsql.DB().QueryRow(ctx, op, query, args...)
	}
	exec, err := r.read(ctx)
	if err != nil {
		return failedRow{err}
	}
	return exec.QueryRowContext(ctx, query, args...)
}

type failedRow struct{ err error }

func (r failedRow) Scan(...any) error { return r.err }

func (r *Repo) lockedRow(ctx context.Context, op, query string, args ...any) scanRow {
	if r.external == nil {
		return r.pgsql.DB().QueryRow(ctx, op, query, args...)
	}
	exec, err := r.write(ctx)
	if err != nil {
		return failedRow{err}
	}
	return exec.QueryRowContext(ctx, query, args...)
}

func (r *Repo) visitRows(ctx context.Context, visit func(scanRow) error, op, query string, args ...any) error {
	if r.external == nil {
		rows, err := r.pgsql.DB().Query(ctx, op, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := visit(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	exec, err := r.read(ctx)
	if err != nil {
		return err
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := visit(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (r *Repo) exec(ctx context.Context, op, query string, args ...any) (int64, error) {
	if r.external == nil {
		tag, err := r.pgsql.DB().Exec(ctx, op, query, args...)
		return tag.RowsAffected(), err
	}
	e, err := r.write(ctx)
	if err != nil {
		return 0, err
	}
	result, err := e.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (r *Repo) execx(ctx context.Context, op string, q pg.Sqlizer) (int64, error) {
	if r.external == nil {
		tag, err := r.pgsql.DB().Execx(ctx, op, q)
		return tag.RowsAffected(), err
	}
	query, args, err := q.ToSql()
	if err != nil {
		return 0, err
	}
	return r.exec(ctx, op, query, args...)
}

func (r *Repo) scanOne(ctx context.Context, op string, dest any, q pg.Sqlizer, lock bool) error {
	if r.external == nil {
		return r.pgsql.DB().ScanOnex(ctx, op, dest, q)
	}
	var exec uploadsql.SQLExecutor
	if lock {
		var err error
		exec, err = r.write(ctx)
		if err != nil {
			return err
		}
	} else {
		var err error
		exec, err = r.read(ctx)
		if err != nil {
			return err
		}
	}
	query, args, err := q.ToSql()
	if err != nil {
		return err
	}
	return sqlscan.Get(ctx, exec, dest, query, args...)
}

func (r *Repo) scanAll(ctx context.Context, op string, dest any, q pg.Sqlizer) error {
	if r.external == nil {
		return r.pgsql.DB().ScanAllx(ctx, op, dest, q)
	}
	query, args, err := q.ToSql()
	if err != nil {
		return err
	}
	exec, err := r.read(ctx)
	if err != nil {
		return err
	}
	return sqlscan.Select(ctx, exec, dest, query, args...)
}

func (r *Repo) getInserted(ctx context.Context, op string, dest any, q pg.Sqlizer) error {
	if r.external == nil {
		return r.pgsql.DB().Getx(ctx, op, dest, q)
	}
	exec, err := r.write(ctx)
	if err != nil {
		return err
	}
	query, args, err := q.ToSql()
	if err != nil {
		return err
	}
	return exec.QueryRowContext(ctx, query, args...).Scan(dest)
}

// RunInTx retains the current file transaction or starts one through its owner.
func (r *Repo) RunInTx(ctx context.Context, f func(context.Context) error) error {
	return r.transaction(ctx, f)
}
