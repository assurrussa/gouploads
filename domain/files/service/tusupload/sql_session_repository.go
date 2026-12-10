package tusupload

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/assurrussa/gouploads/internal/identity"
	"github.com/assurrussa/gouploads/internal/uploadtables"
)

// SQLSessionTransactions supplies the same write transaction used for upload
// handoff. MySQL must use READ COMMITTED; SQLite must lock the writer before
// reading. A caller's context must not cross runtime or database boundaries.
type SQLSessionTransactions interface {
	RunInTx(ctx context.Context, fn func(context.Context) error) error
	Tx(ctx context.Context) (*sql.Tx, error)
}

// sqlSessionRepository persists the S3 store's session state on MySQL or SQLite.
// Control fields are independent typed SQL columns; remaining state is JSON.
type sqlSessionRepository struct {
	pool          *sql.DB
	tx            SQLSessionTransactions
	lock          string
	clockMicros   string
	sessions      string
	finalizations string
}

// SQLSessionRepository is retained as an alias for source compatibility.
// Host applications should use host.NewSQLTusStore.
type SQLSessionRepository = sqlSessionRepository

const sqlSessionColumns = "id, finalization_key, status, revision, expires_at, object_path, " +
	"multipart_upload_id, lease_owner, lease_until, payload"

var _ sessionRepository = (*sqlSessionRepository)(nil)

// NewSQLSessionRepository does not run migrations or take ownership of pool.
func NewSQLSessionRepository(dialect string, pool *sql.DB, tx SQLSessionTransactions) (*SQLSessionRepository, error) {
	return newNamedSQLSessionRepository(dialect, pool, tx, "gouploads_tus_sessions", "gouploads_finalizations")
}

func newNamedSQLSessionRepository(
	dialect string, pool *sql.DB, tx SQLSessionTransactions, sessions, finalizations string,
) (*sqlSessionRepository, error) {
	if pool == nil || tx == nil {
		return nil, errors.New("tus SQL session repository requires a pool and transaction runner")
	}
	for _, name := range []string{sessions, finalizations} {
		if err := uploadtables.Validate(name); err != nil {
			return nil, err
		}
	}
	if sessions == finalizations {
		return nil, errors.New("tus sessions and upload finalizations require different tables")
	}
	r := &sqlSessionRepository{pool: pool, tx: tx, sessions: `"` + sessions + `"`, finalizations: `"` + finalizations + `"`}
	switch dialect {
	case "mysql":
		r.sessions = "`" + sessions + "`"
		r.finalizations = "`" + finalizations + "`"
		r.lock = " FOR UPDATE"
		r.clockMicros = "CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED)"
	case "sqlite":
		// SQLite's built-in time functions have millisecond resolution. Keep
		// arithmetic integral so Julian-day rounding cannot move the fence.
		r.clockMicros = "(CAST(strftime('%s','now') AS INTEGER)*1000000 + CAST(substr(strftime('%f','now'),4,3) AS INTEGER)*1000)"
	default:
		return nil, fmt.Errorf("unsupported tus SQL session dialect %q", dialect)
	}
	return r, nil
}

type sqlSessionRow struct {
	s3Session
	owner sql.NullString
	until sql.NullInt64
}

// sqlSessionPayload includes no duplicated control fields.
//
//nolint:tagliatelle // Keep the original persisted JSON member names.
type sqlSessionPayload struct {
	UploadLength int64                 `json:"UploadLength"`
	Offset       int64                 `json:"Offset"`
	Metadata     map[string]string     `json:"Metadata"`
	OriginalName string                `json:"OriginalName"`
	FileName     string                `json:"FileName"`
	MimeType     string                `json:"MimeType"`
	OwnerID      int64                 `json:"OwnerID"`
	OwnerUUID    identity.UserID       `json:"OwnerUUID"`
	Parts        map[int32]durablePart `json:"Parts"`
	CreatedAt    time.Time             `json:"CreatedAt"`
	UpdatedAt    time.Time             `json:"UpdatedAt"`
}

func encodeSQLSession(s s3Session) ([]byte, error) {
	return json.Marshal(sqlSessionPayload{
		UploadLength: s.UploadLength, Offset: s.Offset, Metadata: s.Metadata,
		OriginalName: s.OriginalName, FileName: s.FileName, MimeType: s.MimeType,
		OwnerID: s.OwnerID, OwnerUUID: s.OwnerUUID, Parts: s.Parts,
		CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	})
}

func scanSQLSession(row *sql.Row) (sqlSessionRow, error) {
	var current sqlSessionRow
	var expiry int64
	var raw []byte
	if err := row.Scan(&current.ID, &current.FinalizationKey, &current.Status, &current.Revision,
		&expiry, &current.Path, &current.UploadID, &current.owner, &current.until, &raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sqlSessionRow{}, ErrNotFound
		}
		return sqlSessionRow{}, fmt.Errorf("scan tus SQL session: %w", err)
	}
	var data sqlSessionPayload
	if err := json.Unmarshal(raw, &data); err != nil {
		return sqlSessionRow{}, fmt.Errorf("decode tus SQL session: %w", err)
	}
	current.UploadLength, current.Offset, current.Metadata = data.UploadLength, data.Offset, data.Metadata
	current.OriginalName, current.FileName, current.MimeType = data.OriginalName, data.FileName, data.MimeType
	current.OwnerID, current.OwnerUUID = data.OwnerID, data.OwnerUUID
	current.Parts = data.Parts
	if current.Parts == nil {
		current.Parts = make(map[int32]durablePart)
	}
	current.CreatedAt, current.UpdatedAt = data.CreatedAt.UTC(), data.UpdatedAt.UTC()
	current.ExpiresAt, current.Quarantined = time.UnixMicro(expiry).UTC(), true
	return current, nil
}

func (r *sqlSessionRepository) Create(ctx context.Context, session s3Session) error {
	payload, err := encodeSQLSession(session)
	if err != nil {
		return err
	}
	//nolint:gosec // Only the validated, quoted table identifier and fixed columns are concatenated.
	_, err = r.pool.ExecContext(ctx, "INSERT INTO "+r.sessions+" ("+sqlSessionColumns+") VALUES(?,?,?,?,?,?,?,?,?,?)",
		session.ID, session.FinalizationKey, session.Status, session.Revision, session.ExpiresAt.UnixMicro(),
		session.Path, session.UploadID, nil, nil, string(payload))
	return err
}

func (r *sqlSessionRepository) Get(ctx context.Context, id string) (s3Session, error) {
	s, err := scanSQLSession(r.pool.QueryRowContext(ctx, "SELECT "+sqlSessionColumns+" FROM "+r.sessions+" WHERE id=?", id))
	return s.s3Session, err
}

func (r *sqlSessionRepository) write(
	ctx context.Context, id string, apply func(context.Context, *sql.Tx, *sqlSessionRow, time.Time) error,
) (s3Session, error) {
	var current sqlSessionRow
	err := r.tx.RunInTx(ctx, func(ctx context.Context) error {
		tx, err := r.tx.Tx(ctx)
		if err != nil {
			return err
		}
		current, err = scanSQLSession(tx.QueryRowContext(ctx, "SELECT "+sqlSessionColumns+" FROM "+r.sessions+" WHERE id=?"+r.lock, id))
		if err != nil {
			return err
		}
		// Read the database clock after obtaining the row or writer lock.
		var now int64
		if err := tx.QueryRowContext(ctx, "SELECT "+r.clockMicros).Scan(&now); err != nil {
			return err
		}
		return apply(ctx, tx, &current, time.UnixMicro(now).UTC())
	})
	return current.s3Session, err
}

func (r *sqlSessionRepository) saveSQLSession(ctx context.Context, tx *sql.Tx, current *sqlSessionRow) error {
	payload, err := encodeSQLSession(current.s3Session)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		//nolint:gosec // Only the validated, quoted table identifier is concatenated.
		"UPDATE "+r.sessions+" SET status=?, revision=?, expires_at=?, lease_owner=?, lease_until=?, payload=? WHERE id=?",
		current.Status, current.Revision, current.ExpiresAt.UnixMicro(), current.owner, current.until, string(payload), current.ID)
	return err
}

func sqlTTL(ttl time.Duration) time.Duration {
	return time.Duration(durationMilliseconds(ttl)) * time.Millisecond
}

func (s *sqlSessionRow) busy(now time.Time) bool {
	return s.until.Valid && s.until.Int64 > now.UnixMicro()
}

func (s *sqlSessionRow) matches(claim sessionClaim) bool {
	return s.owner.Valid && s.owner.String == claim.Owner && s.Revision == claim.Fence
}

func (s *sqlSessionRow) take(owner string, now time.Time, ttl time.Duration) {
	s.owner = sql.NullString{String: owner, Valid: true}
	s.until = sql.NullInt64{Int64: now.Add(sqlTTL(ttl)).UnixMicro(), Valid: true}
	s.Revision++
	s.UpdatedAt = now
}

func (s *sqlSessionRow) release(now time.Time) {
	s.owner, s.until = sql.NullString{}, sql.NullInt64{}
	s.Revision++
	s.UpdatedAt = now
}

func (s *sqlSessionRow) touch(now time.Time, ttl time.Duration) {
	if expiry := now.Add(sqlTTL(ttl)); s.ExpiresAt.Before(expiry) {
		s.ExpiresAt = expiry
	}
	s.UpdatedAt = now
}

func (r *sqlSessionRepository) ClaimAppend(ctx context.Context, id string, expectedOffset int64,
	owner string, leaseTTL, sessionTTL time.Duration,
) (s3Session, sessionClaim, error) {
	s, err := r.write(ctx, id, func(ctx context.Context, tx *sql.Tx, s *sqlSessionRow, now time.Time) error {
		if s.Status == StatusReady {
			return ErrUploadFinalized
		}
		if s.Offset != expectedOffset {
			return ErrOffsetMismatch
		}
		if s.Status != StatusActive || (s.busy(now) && (!s.owner.Valid || s.owner.String != owner)) {
			return ErrUploadBusy
		}
		s.take(owner, now, leaseTTL)
		s.touch(now, sessionTTL)
		return r.saveSQLSession(ctx, tx, s)
	})
	if err != nil {
		if errors.Is(err, ErrUploadFinalized) {
			return s3Session{}, sessionClaim{}, err
		}
		return s, sessionClaim{}, err
	}
	return s, sessionClaim{Owner: owner, Fence: s.Revision}, nil
}

func (r *sqlSessionRepository) CommitPart(ctx context.Context, id string, claim sessionClaim, expectedOffset int64,
	part durablePart, mimeType string, sessionTTL time.Duration,
) (s3Session, error) {
	s, err := r.write(ctx, id, func(ctx context.Context, tx *sql.Tx, s *sqlSessionRow, now time.Time) error {
		if !s.matches(claim) || !s.busy(now) || s.Status != StatusActive || s.Offset != expectedOffset {
			return ErrFenceLost
		}
		s.Parts[part.Number] = part
		s.Offset += part.Size
		if s.MimeType == "" {
			s.MimeType = mimeType
		}
		s.release(now)
		s.touch(now, sessionTTL)
		return r.saveSQLSession(ctx, tx, s)
	})
	if err != nil {
		return s3Session{}, err
	}
	return s, nil
}

func (r *sqlSessionRepository) ClaimFinalize(
	ctx context.Context, id, owner string, leaseTTL, sessionTTL time.Duration,
) (s3Session, sessionClaim, error) {
	s, err := r.write(ctx, id, func(ctx context.Context, tx *sql.Tx, s *sqlSessionRow, now time.Time) error {
		if s.Status == StatusReady {
			return ErrUploadFinalized
		}
		if s.Offset != s.UploadLength {
			return ErrOffsetMismatch
		}
		if (s.Status != StatusActive && s.Status != StatusFinalizing) ||
			(s.busy(now) && (!s.owner.Valid || s.owner.String != owner)) {
			return ErrUploadBusy
		}
		s.Status = StatusFinalizing
		s.take(owner, now, leaseTTL)
		s.touch(now, sessionTTL)
		return r.saveSQLSession(ctx, tx, s)
	})
	if err != nil {
		return s, sessionClaim{}, err
	}
	return s, sessionClaim{Owner: owner, Fence: s.Revision}, nil
}

func (r *sqlSessionRepository) CommitFinalize(ctx context.Context, id string, claim sessionClaim) (s3Session, error) {
	s, err := r.write(ctx, id, func(ctx context.Context, tx *sql.Tx, s *sqlSessionRow, now time.Time) error {
		if !s.matches(claim) || !s.busy(now) || s.Status != StatusFinalizing {
			return ErrFenceLost
		}
		s.Status = StatusReady
		s.release(now)
		return r.saveSQLSession(ctx, tx, s)
	})
	if errors.Is(err, ErrNotFound) {
		return s3Session{}, ErrFenceLost
	}
	if err != nil {
		return s3Session{}, err
	}
	return s, nil
}

func (r *sqlSessionRepository) Release(ctx context.Context, id string, claim sessionClaim) error {
	_, err := r.write(ctx, id, func(ctx context.Context, tx *sql.Tx, s *sqlSessionRow, now time.Time) error {
		if !s.matches(claim) {
			return nil
		}
		s.release(now)
		return r.saveSQLSession(ctx, tx, s)
	})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (r *sqlSessionRepository) Delete(ctx context.Context, id string) error {
	//nolint:gosec // Only the validated, quoted table identifier is concatenated.
	tag, err := r.pool.ExecContext(ctx, "DELETE FROM "+r.sessions+" WHERE id=?", id)
	if err != nil {
		return err
	}
	rows, err := tag.RowsAffected()
	if err == nil && rows == 0 {
		err = ErrNotFound
	}
	return err
}

func (r *sqlSessionRepository) ListExpired(ctx context.Context, before time.Time, limit int) ([]string, error) {
	if limit <= 0 {
		return []string{}, nil
	}
	rows, err := r.pool.QueryContext(ctx,
		//nolint:gosec // The table is validated and quoted; the clock is a fixed dialect expression.
		"SELECT id FROM "+r.sessions+" WHERE expires_at<? AND (lease_until IS NULL OR lease_until<="+r.clockMicros+
			") ORDER BY expires_at,id LIMIT ?", before.UnixMicro(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *sqlSessionRepository) HasMultipart(ctx context.Context, path, uploadID string) (bool, error) {
	var exists bool
	err := r.pool.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM "+r.sessions+" WHERE object_path=? AND multipart_upload_id=? AND status<>'ready')",
		path, uploadID,
	).Scan(&exists)
	return exists, err
}

func (r *sqlSessionRepository) TouchReady(ctx context.Context, id string, ttl time.Duration) (s3Session, error) {
	s, err := r.write(ctx, id, func(ctx context.Context, tx *sql.Tx, s *sqlSessionRow, now time.Time) error {
		if s.Status != StatusReady {
			return ErrUploadBusy
		}
		s.touch(now, ttl)
		return r.saveSQLSession(ctx, tx, s)
	})
	if errors.Is(err, ErrNotFound) {
		return s3Session{}, ErrUploadBusy
	}
	if err != nil {
		return s3Session{}, err
	}
	return s, nil
}

func (r *sqlSessionRepository) ClaimCleanup(
	ctx context.Context, id string, before time.Time, owner string, ttl time.Duration,
) (cleanupClaim, error) {
	var result cleanupClaim
	_, err := r.write(ctx, id, func(ctx context.Context, tx *sql.Tx, s *sqlSessionRow, now time.Time) error {
		if s.busy(now) || (!before.IsZero() && s.ExpiresAt.UnixMicro() >= before.UnixMicro()) {
			return ErrUploadBusy
		}
		// Handoff must also lock this session row. Do not lock the handoff
		// row: a handoff waiting for this session may already have claimed it.
		var keep bool
		err := tx.QueryRowContext(ctx,
			"SELECT EXISTS(SELECT 1 FROM "+r.finalizations+" WHERE finalization_key=? AND file_id IS NOT NULL)",
			s.FinalizationKey,
		).Scan(&keep)
		if err != nil {
			return err
		}
		s.Status = StatusCleaning
		s.take(owner, now, ttl)
		if err := r.saveSQLSession(ctx, tx, s); err != nil {
			return err
		}
		result = cleanupClaim{Session: s.s3Session, Claim: sessionClaim{Owner: owner, Fence: s.Revision}, KeepObject: keep}
		return nil
	})
	if err != nil {
		return cleanupClaim{}, err
	}
	return result, nil
}

func (r *sqlSessionRepository) DeleteClaimed(ctx context.Context, id string, claim sessionClaim) error {
	_, err := r.write(ctx, id, func(ctx context.Context, tx *sql.Tx, s *sqlSessionRow, now time.Time) error {
		if !s.matches(claim) || !s.busy(now) || s.Status != StatusCleaning {
			return ErrFenceLost
		}
		//nolint:gosec // Only the validated, quoted table identifier is concatenated.
		_, err := tx.ExecContext(ctx, "DELETE FROM "+r.sessions+" WHERE id=?", id)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return ErrFenceLost
	}
	return err
}
