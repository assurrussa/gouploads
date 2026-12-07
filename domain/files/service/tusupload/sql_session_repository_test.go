//nolint:testpackage // Lifecycle tests exercise private session payload and lease fencing.
package tusupload

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/assurrussa/gouploads/internal/identity"
)

type sqlSessionTestTxKey struct{}

type sqlSessionTestTx struct{ db *sql.DB }

func (t sqlSessionTestTx) RunInTx(ctx context.Context, f func(context.Context) error) error {
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := f(context.WithValue(ctx, sqlSessionTestTxKey{}, tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func (sqlSessionTestTx) Tx(ctx context.Context) (*sql.Tx, error) {
	tx, _ := ctx.Value(sqlSessionTestTxKey{}).(*sql.Tx)
	if tx == nil {
		return nil, sql.ErrTxDone
	}
	return tx, nil
}

func TestSQLSessionRepositoryLifecycle(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, `
CREATE TABLE gouploads_tus_sessions (
    id TEXT PRIMARY KEY, finalization_key TEXT NOT NULL UNIQUE, status TEXT NOT NULL,
    lease_owner TEXT, lease_until INTEGER, revision INTEGER NOT NULL, expires_at INTEGER NOT NULL,
    object_path TEXT NOT NULL, multipart_upload_id TEXT NOT NULL, payload TEXT NOT NULL
);
CREATE TABLE gouploads_finalizations (finalization_key TEXT PRIMARY KEY, file_id INTEGER);`)
	require.NoError(t, err)
	repo, err := NewSQLSessionRepository("sqlite", db, sqlSessionTestTx{db})
	require.NoError(t, err)
	actor := identity.NewUserID()
	initial := s3Session{
		Session: Session{
			ID: "upload", FinalizationKey: "finalization", Path: "key", UploadLength: 3,
			Metadata: map[string]string{"draft": "7"}, OriginalName: "draft.png", FileName: "draft.png",
			OwnerID: 42, OwnerUUID: actor, Revision: 1, Status: StatusActive,
			CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
		},
		UploadID: "remote", ExpiresAt: time.Now().Add(-time.Minute).UTC(),
	}
	require.NoError(t, repo.Create(ctx, initial))
	current, err := repo.Get(ctx, initial.ID)
	require.NoError(t, err)
	require.Equal(t, actor, current.OwnerUUID)
	require.Equal(t, initial.Metadata, current.Metadata)
	require.True(t, current.Quarantined)
	expired, err := repo.ListExpired(ctx, time.Now(), 1)
	require.NoError(t, err)
	require.Equal(t, []string{initial.ID}, expired)
	exists, err := repo.HasMultipart(ctx, initial.Path, initial.UploadID)
	require.NoError(t, err)
	require.True(t, exists)

	_, _, err = repo.ClaimAppend(ctx, initial.ID, 1, "old", time.Minute, time.Minute)
	require.ErrorIs(t, err, ErrOffsetMismatch)
	_, old, err := repo.ClaimAppend(ctx, initial.ID, 0, "old", time.Minute, time.Minute)
	require.NoError(t, err)
	_, _, err = repo.ClaimAppend(ctx, initial.ID, 0, "new", time.Minute, time.Minute)
	require.ErrorIs(t, err, ErrUploadBusy)
	_, err = db.ExecContext(ctx, "UPDATE gouploads_tus_sessions SET lease_until=0 WHERE id=?", initial.ID)
	require.NoError(t, err)
	part := durablePart{Number: 1, Size: 3, ETag: "etag", ChecksumSHA256: "sha"}
	_, err = repo.CommitPart(ctx, initial.ID, old, 0, part, "image/png", time.Minute)
	require.ErrorIs(t, err, ErrFenceLost)
	_, newest, err := repo.ClaimAppend(ctx, initial.ID, 0, "new", time.Minute, time.Minute)
	require.NoError(t, err)
	require.NoError(t, repo.Release(ctx, initial.ID, old)) // Old release must not clear new lease.
	current, err = repo.CommitPart(ctx, initial.ID, newest, 0, part, "image/png", time.Minute)
	require.NoError(t, err)
	require.EqualValues(t, 3, current.Offset)
	require.Equal(t, part, current.Parts[1])
	require.Equal(t, "image/png", current.MimeType)

	_, finishing, err := repo.ClaimFinalize(ctx, initial.ID, "complete", time.Minute, time.Minute)
	require.NoError(t, err)
	current, err = repo.CommitFinalize(ctx, initial.ID, finishing)
	require.NoError(t, err)
	require.Equal(t, StatusReady, current.Status)
	_, _, err = repo.ClaimFinalize(ctx, initial.ID, "complete", time.Minute, time.Minute)
	require.ErrorIs(t, err, ErrUploadFinalized)
	exists, err = repo.HasMultipart(ctx, initial.Path, initial.UploadID)
	require.NoError(t, err)
	require.False(t, exists)

	_, err = repo.ClaimCleanup(ctx, initial.ID, time.Now(), "cleanup", time.Minute)
	require.ErrorIs(t, err, ErrUploadBusy) // Ready session is not expired.
	_, err = db.ExecContext(ctx, "INSERT INTO gouploads_finalizations VALUES (?,?)", initial.FinalizationKey, 99)
	require.NoError(t, err)
	cleaning, err := repo.ClaimCleanup(ctx, initial.ID, time.Time{}, "cleanup", time.Minute)
	require.NoError(t, err)
	require.True(t, cleaning.KeepObject)
	_, err = repo.TouchReady(ctx, initial.ID, time.Minute)
	require.ErrorIs(t, err, ErrUploadBusy)
	require.ErrorIs(t, repo.DeleteClaimed(ctx, initial.ID, finishing), ErrFenceLost)
	require.NoError(t, repo.DeleteClaimed(ctx, initial.ID, cleaning.Claim))
	_, err = repo.Get(ctx, initial.ID)
	require.ErrorIs(t, err, ErrNotFound)
}
