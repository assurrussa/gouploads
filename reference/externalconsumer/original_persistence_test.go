package externalconsumer_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	outboxtypes "github.com/assurrussa/outbox/shared/types"
	"github.com/stretchr/testify/require"

	"github.com/assurrussa/gouploads/host"
)

// These test doubles prove the complete application-facing construction
// contract can be implemented with only public GoUploads types. They are not
// database implementations and must never execute a write in this test.
type consumerFiles struct{}

func (*consumerFiles) List(context.Context, host.ListFilters) ([]host.File, int, error) {
	panic("unexpected list")
}

func (*consumerFiles) Create(context.Context, host.File) (int64, error) {
	panic("unexpected create")
}

func (*consumerFiles) GetByID(context.Context, int64) (host.File, error) {
	panic("unexpected get")
}

func (*consumerFiles) GetByIDForUpdate(context.Context, int64) (host.File, error) {
	panic("unexpected lock")
}

func (*consumerFiles) Update(context.Context, int64, host.File) error {
	panic("unexpected update")
}

func (*consumerFiles) DeleteByID(context.Context, int64) error {
	panic("unexpected delete")
}

func (*consumerFiles) ClearPrimary(context.Context, string, int64, int64) error {
	panic("unexpected clear primary")
}

func (*consumerFiles) SetPrimary(context.Context, int64, string, int64) error {
	panic("unexpected set primary")
}

func (*consumerFiles) FinalizeUpload(context.Context, string, string, bool,
	func(context.Context) (host.File, error),
) (host.File, error) {
	panic("unexpected finalize")
}

func (*consumerFiles) GetDeletionPlanForUpdate(context.Context, int64) (host.DeletionPlan, bool, error) {
	panic("unexpected lock deletion plan")
}

func (*consumerFiles) SaveDeletionPlan(context.Context, host.DeletionPlan) error {
	panic("unexpected save deletion plan")
}

func (*consumerFiles) CompleteDeletionPlan(context.Context, int64) error {
	panic("unexpected complete deletion plan")
}

var _ host.OriginalFilePersistence = (*consumerFiles)(nil)

type consumerTx struct{}

func (consumerTx) RunInTx(context.Context, func(context.Context) error) error {
	panic("unexpected transaction during construction")
}

type consumerJobs struct{}

func (consumerJobs) Put(context.Context, string, string, time.Time) (outboxtypes.JobID, error) {
	panic("unexpected enqueue during construction")
}

func TestOriginalRuntimeWithCallerPersistence(t *testing.T) {
	t.Parallel()

	cfg := host.StorageConfig{Local: host.StorageLocalConfig{Root: t.TempDir()}}
	files := &consumerFiles{}
	deps := host.OriginalPersistence{Files: files, Transaction: consumerTx{}, Outbox: consumerJobs{}}
	runtime, err := host.NewOriginalRuntimeWithPersistence(cfg, deps)
	require.NoError(t, err)
	require.Same(t, files, runtime.Files)
	require.NotNil(t, runtime.Uploader)
	require.NotNil(t, runtime.Finalizer)
	require.Len(t, runtime.Jobs, 2)
	require.DirExists(t, filepath.Join(cfg.Local.Root, "tmp", "tus"))

	deps.TusStore = runtime.TusStore
	injected, err := host.NewOriginalRuntimeWithPersistence(cfg, deps)
	require.NoError(t, err)
	require.Same(t, runtime.TusStore, injected.TusStore)

	var nilFiles *consumerFiles
	deps.Files = nilFiles
	_, err = host.NewOriginalRuntimeWithPersistence(cfg, deps)
	require.Error(t, err)
}

func TestStreamingOriginalRuntimeThroughHostFacade(t *testing.T) {
	t.Parallel()

	const copyTimeout = 2 * time.Minute
	cfg := host.StorageConfig{Local: host.StorageLocalConfig{Root: t.TempDir()}}
	cfg.EnableStreamingOriginals(copyTimeout)
	deps := host.OriginalPersistence{Files: &consumerFiles{}, Transaction: consumerTx{}, Outbox: consumerJobs{}}
	runtime, err := host.NewOriginalRuntimeWithPersistence(cfg, deps)
	require.NoError(t, err)
	require.Len(t, runtime.Jobs, 2)
	require.Equal(t, "finalize_original_file", runtime.Jobs[0].Name())
	require.Greater(t, runtime.Jobs[0].ExecutionTimeout(), copyTimeout)
}

func TestOriginalRuntimeWithCallerPersistenceRequiresS3Handoff(t *testing.T) {
	t.Parallel()
	cfg := host.StorageConfig{Driver: host.StorageDriverS3}
	deps := host.OriginalPersistence{Files: &consumerFiles{}, Transaction: consumerTx{}, Outbox: consumerJobs{}}
	runtime, err := host.NewOriginalRuntimeWithPersistence(cfg, deps)
	require.ErrorContains(t, err, "durable S3 TUS store")
	require.Nil(t, runtime)
}
