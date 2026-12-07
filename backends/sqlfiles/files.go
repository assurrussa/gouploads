package sqlfiles

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/assurrussa/gouploads/host"
)

const (
	mutable = "user_id, manager_id, object_type, object_id, original_filename, filename, folder_path, provider, size, mime_type, moderate, block_cause, name, description, file_type, position, is_primary, url, locale, data, published_at"
	reads   = "id, " + mutable + ", slug, created_at, updated_at, deleted_at"
)

type scanner interface{ Scan(...any) error }

func scanFile(row scanner) (host.File, error) {
	var f host.File
	var data []byte
	var published, deleted sql.NullInt64
	var created, updated int64
	err := row.Scan(&f.ID, &f.UserID, &f.ManagerID, &f.ObjectType, &f.ObjectID, &f.OriginalFileName, &f.FileName,
		&f.FolderPath, &f.Provider, &f.Size, &f.MimeType, &f.Moderate, &f.BlockCause, &f.Name, &f.Description, &f.FileType, &f.Position,
		&f.IsPrimary, &f.URL, &f.Locale, &data, &published, &f.Slug, &created, &updated, &deleted)
	if err != nil {
		return host.File{}, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &f.Data); err != nil {
			return host.File{}, fmt.Errorf("decode metadata: %w", err)
		}
	}
	f.CreatedAt, f.UpdatedAt = time.UnixMicro(created).UTC(), time.UnixMicro(updated).UTC()
	if published.Valid {
		f.PublishedAt = sql.NullTime{Time: time.UnixMicro(published.Int64).UTC(), Valid: true}
	}
	if deleted.Valid {
		f.DeletedAt = sql.NullTime{Time: time.UnixMicro(deleted.Int64).UTC(), Valid: true}
	}
	return f, nil
}

func fileValues(f host.File) ([]any, error) {
	data, err := json.Marshal(f.Data)
	if err != nil {
		return nil, err
	}
	var published any
	if f.PublishedAt.Valid {
		published = f.PublishedAt.Time.UnixMicro()
	}
	return []any{
		f.UserID, f.ManagerID, f.ObjectType.String(), f.ObjectID, f.OriginalFileName, f.FileName, f.FolderPath,
		f.Provider, f.Size, f.MimeType, f.Moderate, f.BlockCause, f.Name, f.Description, int64(f.FileType), f.Position,
		f.IsPrimary, f.URL, f.Locale, string(data), published,
	}, nil
}

func (s *Store) Create(ctx context.Context, file host.File) (int64, error) {
	e, err := s.writeExecutor(ctx)
	if err != nil {
		return 0, err
	}
	args, err := fileValues(file)
	if err != nil {
		return 0, err
	}
	args = append(args, file.Slug, file.CreatedAt.UnixMicro(), file.UpdatedAt.UnixMicro())
	q := "INSERT INTO " + s.table(s.tables.Files) + " (" + mutable + ",slug,created_at,updated_at) VALUES (" + strings.Repeat("?,", len(args)-1) + "?)"
	result, err := e.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func (s *Store) Update(ctx context.Context, id int64, file host.File) error {
	if id <= 0 {
		return errors.New("sqlfiles: invalid file id")
	}
	e, err := s.writeExecutor(ctx)
	if err != nil {
		return err
	}
	args, err := fileValues(file)
	if err != nil {
		return err
	}
	args = append(args, time.Now().UnixMicro(), id)
	q := "UPDATE " + s.table(s.tables.Files) + " SET " + strings.ReplaceAll(mutable, ", ", "=?, ") + "=?, updated_at=? WHERE id=? AND deleted_at IS NULL"
	tag, err := e.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, err := tag.RowsAffected(); err != nil || n > 0 {
		return err
	}
	// A MySQL pool not using CLIENT_FOUND_ROWS can return zero for a
	// no-op UPDATE. Treat a live file as success, not a missing-file error.
	current, err := s.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if current.ID == 0 {
		return host.ErrFileNotFound
	}
	return nil
}

func (s *Store) get(ctx context.Context, e host.SQLExecutor, id int64, suffix string) (host.File, error) {
	if id <= 0 {
		return host.File{}, errors.New("sqlfiles: invalid file id")
	}
	f, err := scanFile(e.QueryRowContext(ctx, "SELECT "+reads+" FROM "+s.table(s.tables.Files)+" WHERE id=? AND deleted_at IS NULL"+suffix, id))
	if errors.Is(err, sql.ErrNoRows) {
		return host.File{}, nil
	}
	return f, err
}

func (s *Store) GetByID(ctx context.Context, id int64) (host.File, error) {
	e, err := s.executor(ctx)
	if err != nil {
		return host.File{}, err
	}
	return s.get(ctx, e, id, "")
}

func (s *Store) GetByIDForUpdate(ctx context.Context, id int64) (host.File, error) {
	tx, err := s.active(ctx)
	if err != nil {
		return host.File{}, err
	}
	return s.get(ctx, tx, id, s.lockingClause())
}

func (s *Store) DeleteByID(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("sqlfiles: invalid file id")
	}
	e, err := s.writeExecutor(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UnixMicro()
	_, err = e.ExecContext(ctx, "UPDATE "+s.table(s.tables.Files)+" SET deleted_at=?,updated_at=? WHERE id=? AND deleted_at IS NULL", now, now, id)
	return err
}

func (s *Store) List(ctx context.Context, f host.ListFilters) ([]host.File, int, error) {
	if f.Limit < 0 || f.Offset < 0 {
		return nil, 0, errors.New("sqlfiles: pagination must be nonnegative")
	}
	if f.Limit == 0 {
		f.Limit = 50
	}
	f.Limit = min(f.Limit, 100)
	where := " WHERE deleted_at IS NULL"
	var args []any
	if f.FileType != "" {
		expr, v, err := fileTypeFilter(f.FileType)
		if err != nil {
			return nil, 0, err
		}
		where += " AND " + expr
		args = append(args, v)
	}
	if f.ObjectType != "" {
		where += " AND object_type=?"
		args = append(args, f.ObjectType)
	}
	if f.ObjectID > 0 {
		where += " AND object_id=?"
		args = append(args, f.ObjectID)
	}
	e, err := s.executor(ctx)
	if err != nil {
		return nil, 0, err
	}
	var total int
	if !f.SkipTotal {
		if err := e.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+s.table(s.tables.Files)+where, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	rows, err := e.QueryContext(ctx, "SELECT "+reads+" FROM "+s.table(s.tables.Files)+where+" ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?", append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var files []host.File
	for rows.Next() {
		file, err := scanFile(rows)
		if err != nil {
			return nil, 0, err
		}
		files = append(files, file)
	}
	return files, total, rows.Err()
}

func fileTypeFilter(raw string) (string, any, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	for _, typ := range []host.FileType{
		host.FileTypeUnknown, host.FileTypeImage, host.FileTypeVideo, host.FileTypePdf,
		host.FileTypeDocx, host.FileTypeLink, host.FileTypeText, host.FileTypeAudio,
	} {
		if value == typ.String() || value == typ.ToString() {
			return "file_type=?", int64(typ), nil
		}
	}
	switch value {
	case "image/", "video/", "audio/", "text/", "application/":
		return "mime_type LIKE ?", value + "%", nil
	case "application/pdf", "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		return "mime_type=?", value, nil
	default:
		return "", nil, fmt.Errorf("sqlfiles: unsupported file type filter %q", raw)
	}
}

func (s *Store) lockPrimary(ctx context.Context, tx host.SQLExecutor, object string, id int64) error {
	if object == "" || id <= 0 {
		return errors.New("sqlfiles: primary object binding is required")
	}
	if s.dialect == SQLite {
		return nil // RunInTx has the writer lock already.
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO "+s.table(s.tables.PrimaryLocks)+"(object_type,object_id) VALUES(?,?) ON DUPLICATE KEY UPDATE object_id="+s.table(s.tables.PrimaryLocks)+".object_id", object, id)
	return err
}

func (s *Store) checkBinding(ctx context.Context, id int64, object string, objectID int64) error {
	file, err := s.GetByIDForUpdate(ctx, id)
	if err != nil {
		return err
	}
	if file.ID == 0 {
		return host.ErrFileNotFound
	}
	if file.ObjectType.String() != object || file.ObjectID == nil || file.ObjectID.Int64() != objectID {
		return host.ErrObjectBindingMismatch
	}
	return nil
}

func (s *Store) ClearPrimary(ctx context.Context, object string, objectID, exclude int64) error {
	return s.RunInTx(ctx, func(ctx context.Context) error {
		tx, _ := s.active(ctx)
		if err := s.lockPrimary(ctx, tx, object, objectID); err != nil {
			return err
		}
		q := "UPDATE " + s.table(s.tables.Files) + " SET is_primary=false,updated_at=? WHERE object_type=? AND object_id=? AND is_primary AND deleted_at IS NULL"
		args := []any{time.Now().UnixMicro(), object, objectID}
		if exclude > 0 {
			if err := s.checkBinding(ctx, exclude, object, objectID); err != nil {
				return err
			}
			q += " AND id<>?"
			args = append(args, exclude)
		}
		_, err := tx.ExecContext(ctx, q, args...)
		return err
	})
}

func (s *Store) SetPrimary(ctx context.Context, id int64, object string, objectID int64) error {
	return s.RunInTx(ctx, func(ctx context.Context) error {
		tx, _ := s.active(ctx)
		if err := s.lockPrimary(ctx, tx, object, objectID); err != nil {
			return err
		}
		if err := s.checkBinding(ctx, id, object, objectID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE "+s.table(s.tables.Files)+" SET is_primary=true,updated_at=? WHERE id=? AND deleted_at IS NULL", time.Now().UnixMicro(), id)
		return err
	})
}
