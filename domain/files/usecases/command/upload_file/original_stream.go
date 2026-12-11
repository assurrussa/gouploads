package uploadfile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/assurrussa/gouploads/domain/files/model"
	"github.com/assurrussa/gouploads/domain/files/shared"
	"github.com/assurrussa/gouploads/internal/filelock"
)

// OriginalCopyTimeout reports the configured per-copy limit. The worker
// budgets additional time for acquiring locks and committing the handoff.
func (u *OriginalUseCase) OriginalCopyTimeout() time.Duration { return u.copyTimeout }

func (u *OriginalUseCase) handleStreamingOriginal(ctx context.Context, fileID int64) error {
	// All serving processes share the local spool. A persistent, bounded
	// set of OS locks serializes writers across processes and SIGKILL
	// releases the lock. Never unlink a live lock inode.
	directory := filepath.Join(u.localSpoolRoot, ".original-locks")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(directory, fmt.Sprintf("%02x.lock", fileID%128)), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	release, err := filelock.Acquire(ctx, lock)
	if err != nil {
		return err
	}
	defer func() { _ = release() }()

	var file model.File
	if err := u.core.transactor.RunInTx(ctx, func(ctx context.Context) error {
		var err error
		file, err = u.repo.GetByIDForUpdate(ctx, fileID)
		return err
	}); err != nil {
		return err
	}
	uploader := file.GetData().Uploader
	if file.ID == 0 || file.DeletedAt.Valid || isCompletedFile(file, uploader) {
		return nil
	}
	if uploader.Status != shared.FileUploadTaskStatusQueued {
		return fmt.Errorf("original file is not queued: %s", uploader.Status)
	}
	source := file.GetFullPath()
	if err := validateOriginalKey(source, u.prefixes); err != nil {
		return err
	}
	copyCtx, cancel := context.WithTimeout(ctx, u.copyTimeout)
	completed, err := u.storeOriginal(copyCtx, file)
	cancel()
	if err != nil {
		return err
	}

	var committed model.File
	var committedUploader shared.FileUploader
	err = u.core.transactor.RunInTx(ctx, func(ctx context.Context) error {
		committed = model.File{}
		current, err := u.repo.GetByIDForUpdate(ctx, fileID)
		if err != nil {
			return err
		}
		if current.ID == 0 || current.DeletedAt.Valid {
			return u.core.enqueueCleanup(ctx, uploader.UserUUID, completed.GetFullPath())
		}
		if isCompletedFile(current, current.GetData().Uploader) {
			if current.GetFullPath() == completed.GetFullPath() {
				return nil
			}
			return u.core.enqueueCleanup(ctx, uploader.UserUUID, completed.GetFullPath())
		}
		if current.Slug != file.Slug || current.GetFullPath() != source || current.Size != file.Size ||
			current.GetData().Uploader.Status != shared.FileUploadTaskStatusQueued {
			return errors.New("original changed while staging the copy")
		}
		// Preserve moderation and other metadata written while bytes were
		// streaming. Only the original payload and its processing state change.
		current.FolderPath, current.FileName = completed.FolderPath, completed.FileName
		current.Size, current.MimeType, current.FileType = completed.Size, completed.MimeType, completed.FileType
		current.URL = ""
		data := current.GetData()
		currentUploader := data.Uploader
		data.Presets, data.Uploader = completed.GetData().Presets, shared.FileUploader{}
		current.SetData(data)
		if err := u.repo.Update(ctx, fileID, current); err != nil {
			return err
		}
		if err := u.core.enqueueAfterJobs(ctx, currentUploader, current); err != nil {
			return err
		}
		if err := u.core.enqueueCleanup(ctx, currentUploader.UserUUID, source); err != nil {
			return err
		}
		committed, committedUploader = current, currentUploader
		return nil
	})
	if err == nil && committed.ID != 0 {
		committed.URL = u.core.publicURL(committed.GetFullPath())
		u.core.publish(ctx, committedUploader.UserUUID, createEvent(committedUploader, committed, shared.FileUploadTaskStatusCompleted))
	}
	return err
}
