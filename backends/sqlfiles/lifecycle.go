package sqlfiles

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/assurrussa/gouploads/host"
)

func (s *Store) FinalizeUpload(ctx context.Context, key, binding string, requireSession bool, create func(context.Context) (host.File, error)) (host.File, error) {
	parsed, err := uuid.Parse(key)
	if err != nil || parsed == uuid.Nil || parsed.String() != key {
		return host.File{}, errors.New("sqlfiles: canonical finalization UUID is required")
	}
	if bytes, err := hex.DecodeString(binding); err != nil || len(bytes) != 32 || create == nil {
		return host.File{}, errors.New("sqlfiles: finalization binding and callback are required")
	}
	var f host.File
	err = s.RunInTx(ctx, func(ctx context.Context) error {
		tx, _ := s.active(ctx)
		claim := "INSERT INTO " + s.table(s.tables.Finalizations) + "(finalization_key,binding_hash) VALUES(?,?) "
		if s.dialect == MySQL {
			claim += "ON DUPLICATE KEY UPDATE finalization_key=" + s.table(s.tables.Finalizations) + ".finalization_key"
		} else {
			claim += "ON CONFLICT(finalization_key) DO NOTHING"
		}
		if _, err := tx.ExecContext(ctx, claim, key, binding); err != nil {
			return err
		}
		var existingBinding string
		var saved sql.NullInt64
		if err := tx.QueryRowContext(ctx, "SELECT binding_hash,file_id FROM "+s.table(s.tables.Finalizations)+" WHERE finalization_key=?"+s.lockingClause(), key).Scan(&existingBinding, &saved); err != nil {
			return err
		}
		if binding != existingBinding {
			return host.ErrFinalizationConflict
		}
		var err error
		if saved.Valid {
			// Match the claim's current read on MySQL: an ambient repeatable-read
			// transaction may otherwise look up the file in an older snapshot.
			f, err = s.GetByIDForUpdate(ctx, saved.Int64)
			if err != nil {
				return err
			}
			if f.ID == 0 {
				return host.ErrFinalizationGone
			}
			return nil
		}
		if requireSession {
			// The S3 cleaner takes this same session-row lock before
			// transitioning to cleaning or checking the committed handoff.
			var status string
			sel := "SELECT status FROM " + s.table(s.tables.TUSSessions) + " WHERE finalization_key=?" + s.lockingClause()
			if err := tx.QueryRowContext(ctx, sel, key).Scan(&status); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return host.ErrFinalizationGone
				}
				return err
			}
			if status != string(host.TusStatusReady) {
				return host.ErrFinalizationConflict
			}
		}
		f, err = create(ctx)
		if err != nil {
			return err
		}
		if f.ID <= 0 {
			return errors.New("sqlfiles: finalization callback returned an empty file")
		}
		tag, err := tx.ExecContext(ctx, "UPDATE "+s.table(s.tables.Finalizations)+" SET file_id=? WHERE finalization_key=? AND file_id IS NULL", f.ID, key)
		if err != nil {
			return err
		}
		if n, err := tag.RowsAffected(); err != nil || n != 1 {
			if err != nil {
				return err
			}
			return errors.New("sqlfiles: lost finalization claim")
		}
		return nil
	})
	if err != nil {
		return host.File{}, err
	}
	return f, nil
}

func (s *Store) GetDeletionPlanForUpdate(ctx context.Context, id int64) (host.DeletionPlan, bool, error) {
	tx, err := s.active(ctx)
	if err != nil {
		return host.DeletionPlan{}, false, err
	}
	var body []byte
	var completed sql.NullInt64
	err = tx.QueryRowContext(ctx, "SELECT payload,completed_at FROM "+s.table(s.tables.FileDeletions)+" WHERE file_id=?"+s.lockingClause(), id).Scan(&body, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return host.DeletionPlan{}, false, nil
	}
	if err != nil {
		return host.DeletionPlan{}, false, err
	}
	var plan host.DeletionPlan
	if err := json.Unmarshal(body, &plan); err != nil {
		return host.DeletionPlan{}, false, err
	}
	if plan.File.ID != id {
		return host.DeletionPlan{}, false, errors.New("sqlfiles: deletion plan file id mismatch")
	}
	plan.Completed = completed.Valid
	return plan, true, nil
}

func (s *Store) SaveDeletionPlan(ctx context.Context, plan host.DeletionPlan) error {
	tx, err := s.active(ctx)
	if err != nil {
		return err
	}
	if plan.File.ID <= 0 {
		return errors.New("sqlfiles: deletion plan requires a file id")
	}
	body, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO "+s.table(s.tables.FileDeletions)+"(file_id,payload) VALUES(?,?)", plan.File.ID, string(body))
	return err
}

func (s *Store) CompleteDeletionPlan(ctx context.Context, id int64) error {
	tx, err := s.active(ctx)
	if err != nil {
		return err
	}
	tag, err := tx.ExecContext(ctx, "UPDATE "+s.table(s.tables.FileDeletions)+" SET completed_at=? WHERE file_id=? AND completed_at IS NULL", time.Now().UnixMicro(), id)
	if err != nil {
		return err
	}
	if n, err := tag.RowsAffected(); err != nil || n != 1 {
		if err != nil {
			return err
		}
		return errors.New("sqlfiles: deletion plan missing or already completed")
	}
	return nil
}
