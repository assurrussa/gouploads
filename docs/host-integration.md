# Host Integration Contract

`gouploads` is reusable through two public package paths:

- `github.com/assurrussa/gouploads/host` for runtime embedding.
- `github.com/assurrussa/gouploads/hosttest` for external consumer tests.

All other packages, including `domain/files/*`, `config`, `di`,
`infrastructure/*`, and `shared/*`, are implementation details unless they are
listed in `reference/externalconsumer`.

## Library Ownership

`gouploads` owns:

- upload file models and public file contracts;
- local and S3 storage configuration contracts;
- TUS store contracts, durable S3 multipart session state, and fencing;
- upload handler and strategy interfaces;
- image/video resize request and callback request contracts;
- upload, resize, listen, and delete outbox job factories;
- cleanup use case factories;
- embedded `files` and `upload_sessions` migrations exposed by
  `host.MigrationsFS`.

The outbox backend owns its own job storage migrations. Host projects must run
those migrations in addition to the `gouploads` file migration.

## Host Ownership

Every host application owns:

- local env/config mapping into `host.StorageConfig`;
- database, transaction manager, logger, and event publisher wiring;
- HTTP route mounting and auth/session middlewares;
- upload context extraction from the host auth/session model;
- upload strategies for project-specific contexts such as `avatar`,
  `rich-text`, `gallery`, or `video`;
- outbox service lifecycle and registration of `host.OutboxJobs`;
- migration execution order;
- media-resizer deployment URL, API token, and callback URL.

Host-owned `object_type` values are supported when they are stable lowercase
identifiers: they must start with `a-z`, contain only `a-z`, `0-9`, or `_`, and
be at most 64 bytes. Values such as `post`, `author`, and `media_asset_2` are
valid. Treat these identifiers as persisted storage contracts; do not derive
them from user input or mutable display names.

The media-resizer process is an external service. `gouploads` only needs its
`/jobs` URL and API token, plus the callback URL that the media-resizer can
reach.

Image and video resizers may use different origins. All artifacts of a video
job, including image previews and thumbnails, are downloaded from the video
resizer's origin. Their `media_type` remains `image` for display and storage;
it does not select a different download origin. Signed downloads still omit
API credentials and reject unrelated origins and redirects.

For private S3 objects, `host.NewSourceURLResolver` signs `GetObject` at
dispatch time against the configured S3 endpoint and staging bucket. The URL
is passed directly to media-resizer; host rewriting and a source proxy are not
supported. Signed query strings must not be logged. Local storage may configure
`StorageLocalConfig.SourceBaseURL` as the backend origin reachable by
media-resizer; relative temporary paths are then composed below
`tmp/uploads/...`. With an empty source base, the legacy shared-filesystem path
flow remains pass-through.

## Minimal Runtime Wiring

1. Map local configuration into `host.StorageConfig`.

   ```go
   cfg := host.StorageConfig{
       Driver: host.StorageDriverS3,
       ProcessingMode: host.ProcessingMediaResizer,
       Public: host.StoragePublicConfig{
           BaseURL: "https://media.example.test",
           Prefix: "media/v1",
       },
       S3: host.StorageS3Config{
           Endpoint: endpoint,
           SourceURLTTL: 15 * time.Minute,
           Region: region,
           Bucket: bucket,
           StagingBucket: stagingBucket, // optional; empty means Bucket
           AccessKey: accessKey,
           SecretKey: secretKey,
           ForcePathStyle: forcePathStyle,
           Timeout: 30 * time.Second,
           MaxRetries: 10,
       },
       Tus: host.StorageTusConfig{
           PartSize: host.ParseSize("8MB"),
           SessionTTL: 24 * time.Hour,
           LeaseTTL: 30 * time.Second,
           StagingPrefix: "staging/v1/tus",
       },
       Image: host.ImagePipelineConfig{
           ResizerHost: resizerJobsURL,
           WebhookCallbackHost: callbackURL,
           ResizerToken: resizerToken,
       },
       Video: host.VideoPipelineConfig{
           ResizerHost: resizerJobsURL,
           WebhookCallbackHost: callbackURL,
           ResizerToken: resizerToken,
       },
   }
   ```

   A local filesystem host with a separate media-resizer should keep public
   delivery and temporary source delivery independent:

   ```go
   cfg := host.StorageConfig{
       AppDomainURL: "https://app.example.test",
       ProcessingMode: host.ProcessingMediaResizer,
       Driver: host.StorageDriverLocal,
       Local: host.StorageLocalConfig{
           Root: "/app/publicdata",
           BaseURL: "",
           SourceBaseURL: "http://backend:8080",
       },
   }
   ```

   Serve finalized files according to their persisted relative keys and configured
   delivery URL. Current finalization uses canonical `media/v1/...` keys by default;
   do not assume every final artifact is below the legacy `uploads/...` prefix.
   `SourceBaseURL` is only for the explicit local media-processing source flow:
   relative `tmp/uploads/...` source paths are resolved beneath that base URL.
   The host owns the source route and its access restrictions; the resolver does
   not install or authorize a route. Do not expose the whole storage root or
   publicly serve `/tmp` or the TUS spool. Original-only mode reads storage directly
   and does not need a source HTTP route.

   With local-driver `OriginalRuntimeDeps.Storage` injection (merged but unreleased),
   the TUS spool still uses `cfg.Local.Root`, while supplied persistence can live
   elsewhere. An authorized host read route can use `runtime.Storage`; do not
   derive final-file locations from the protocol spool root. See
   [caller-owned storage](standalone-uploads.md#caller-owned-storage).

   Provider profiles are ordinary values of that same struct, not presets:

   - local MinIO: `Endpoint=http://s3server:9000`, `Region=us-east-1`,
     `ForcePathStyle=true`, and a delivery base such as
     `http://minio.localhost/media`;
   - Yandex Object Storage: `Endpoint=https://storage.yandexcloud.net`,
     `Region=ru-central1`, `ForcePathStyle=true`, with a separately configured
     custom delivery origin;
   - Selectel path-style: `Endpoint=https://s3.<pool>.storage.selcloud.ru`,
     `Region=<pool>`, `ForcePathStyle=true`, with its own delivery origin.

   Credentials, bucket names, and delivery origins remain host-owned. Do not
   derive behavior from a provider name.

2. Run all `host.MigrationFiles()` and build the TUS store. S3 mode requires
   the same PostgreSQL client used by the host composition root:

   ```go
   tusStore, err := host.NewTusStore(cfg, database)
   ```

   Add `host.BootstrapDependencies()` to the host dependency container if the
   host uses `godi`; its TUS provider has the same database requirement.

3. Build an upload handler with host-owned auth context extraction.

   ```go
   handler := host.NewUploadHandlerWithPolicy(
       uploader,
       fileRepo,
       tusStore,
       logger,
       func(ctx context.Context, metadata map[string]string) (host.UploadContext, error) {
           auth := currentAuth(ctx)
           return host.UploadContext{
               UserID: auth.ID,
               UserUUID: auth.UUID,
               SessionID: auth.SessionID,
               Metadata: metadata,
           }, nil
       },
       func(path string) string {
           return host.ComposeFileURL(host.FilesBaseURL(cfg), host.FilesBucket(cfg), path)
       },
       host.UploadHandlerPolicy{
           Authorize: authorizeUploadObject, // check actor, action and actual File object binding
           ResolveActor: resolveUploadActor, // return managerID, userID and error for this host
       },
   )
   handler.RegisterStrategy("default", defaultStrategy)
   handler.RegisterStrategy("rich-text", richTextStrategy)
   ```

   The zero policy denies requests. `TrustRouteGuards: true` is appropriate only
   when every mounted operation already checks access to the actual object.
   The legacy `NewUploadHandler` keeps that route-guard-owned authorization
   contract. Unknown nonempty strategy names are rejected in both constructors;
   set `AllowDefaultStrategy` explicitly when the unnamed default is needed.

4. Mount the transport adapter.

   ```go
   host.NewFiberUploadHandler(handler).RegisterGroupRoutes("/files", app)
   ```

   For original-only wiring, `OriginalRuntimeDeps.ContentScanner` accepts an
   optional `host.ContentScanner`. It scans a complete private spool before
   publication, and the same bytes are stored. Nil provides no content approval.
   `OriginalRuntimeDeps.Storage` optionally provides caller-owned persistence
   in local-driver mode. Staging, scanner reads, finalization and deletion share
   that instance; local TUS still spools locally before passing its reader to it.
   S3 overrides are rejected because the key-only handoff cannot prove backend
   compatibility. See [storage ownership and example](standalone-uploads.md#caller-owned-storage).
   TUS completion forwards `ReaderRequest.FinalizationKey`; ready sessions remain
   until TTL. Repeats return the same file and cannot resurrect a deleted result.
   Custom `TaskUploader` implementations must persist the handoff atomically with
   their file/outbox job, including `upload_finalizations` when using the built-in
   S3 cleaner. The shipped uploader and repository implement this protocol. Run
   all embedded lifecycle migrations before new workers.

   Batch upload is non-atomic: `*host.BatchError` identifies `FailedIndex`, while
   returned files are the successful prefix. HTTP returns 207 for partial success.
   Retry only unaccepted entries. See [lifecycle hardening](review-hardening.md)
   for deletion plans and coordinated worker rollout.

5. Mount the media-resizer callback route in the host API and convert the HTTP
   request body into `host.BuildListenResizeRequest(...)`, then call
   `host.ListenResizeHandler`.

6. Register background upload jobs in the host outbox service. Logging is
   optional: omit `Logger` for silent operation, or pass a `*slog.Logger`
   or an implementation of `host.Logger` to keep the host's logging setup.
   For the configuration-based DI module, use `host.BootstrapDependenciesWithLogger(log)`
   instead of registering a particular logger package in the container.

   ```go
   for _, job := range host.OutboxJobs(host.OutboxJobDeps{
       Logger: logger,
       UseCaseSendResize: sendResize,
       UseCaseListenResize: listenResize,
       UseCaseUploadFile: uploadFile,
       UseCaseDeleteFile: deleteFile,
   }) {
       outbox.MustRegisterJob(job)
   }
   ```

7. Register cleanup tasks with `host.NewCleanFilesUseCase` and
   `host.NewCleanTusUseCase` if the host runs scheduled cleanup.

## Migrations

Hosts can read the file table migrations directly from the public host facade:

```go
migrationFS, err := host.MigrationsFS()
files, err := host.MigrationFiles()
```

Use these files with an `fs.FS` capable migration runner, or copy the SQL into
the host migration tree during release preparation. Keep the version prefix
stable so repeated host deployments do not create duplicate migration history.

The host must also run the outbox backend migrations used by its outbox storage
implementation.

The `upload_sessions` migration is mandatory for S3 TUS. Protocol metadata,
part checksums, offset, lease owner, monotonic fencing revision, expiry, and the
stable finalization key live in PostgreSQL. Redis may still be used elsewhere
by the host, but it is not the source of truth for TUS sessions.

## Durable S3 TUS Semantics

- Each PATCH claims a short database-clock lease and increments `revision`.
- Only the matching lease owner and revision can commit the uploaded part and
  advance `Upload-Offset`; stale replicas receive a conflict.
- A retry after a crash compares part number, size, ETag, and SHA-256 through
  S3 `ListParts` before reusing an already uploaded part. Finalization requires
  the durable part number, size, and ETag to match; it also compares SHA-256
  when the S3-compatible provider includes that optional field in `ListParts`.
  Providers such as Yandex Object Storage omit it from that response.
- Finalization is fenced and repeatable. A completed object is recovered with
  `HeadObject` if the process died after S3 completion but before the database
  commit. `FinalizationKey` is stable across retries for downstream idempotency.
- Incomplete objects use `Cache-Control: private,no-store` in the staging
  bucket/prefix. No object ACL is sent. Protocol completion does not make an
  object public; media finalization writes immutable artifacts under the
  configured public prefix.
- Cleanup also lists old multipart uploads under that prefix and aborts entries
  that have no matching durable session. The cleanup threshold protects an
  in-flight CreateMultipartUpload-to-database-insert window.
- PostgreSQL sessions already store `expires_at = last_activity + SessionTTL`.
  The S3 cleanup adapter converts the host activity threshold before comparing
  it with `expires_at`, so an abandoned session waits one TTL plus the nearest
  scheduler interval, not two TTL periods.
- `STORAGE_TUS_PART_SIZE` is the exact size of every non-final PATCH. The final
  PATCH may be smaller. The transport rejects concurrent offsets and invalid
  intermediate chunk sizes.

## Delivery and live storage check

`StoragePublicConfig.BaseURL` is the complete delivery prefix; it may be an
origin such as `https://media.example.test` or a local path-style prefix such
as `http://minio.localhost/media`. `FilesBucket` is intentionally empty for the
portable contract. Final object keys and DB rows therefore survive a provider
or DNS change without rewriting content.

Hosts should expose an explicit operator command around:

```go
checker, err := host.NewStorageContractChecker(cfg)
report, err := checker.Check(ctx)
```

Do not run it at application startup. The checker creates unique staging and
final probe keys, never calls `ListBucket`, validates anonymous/private and
presigned/public reads including Range and immutable cache metadata, then
attempts authenticated cleanup even after failure.

## Test Support

Consumer tests may import `github.com/assurrussa/gouploads/hosttest` for stable
test-only contracts such as storage payload aliases and resize callback
matchers. Those aliases are part of the `hosttest` contract; consumers should
still import them through `hosttest`, not through `infrastructure/storage/*` or
other internal package paths.

When a consumer builds with `-tags integration`, `hosttest` also exposes
PostgreSQL database helpers:

```go
pool, db, cleanup := hosttest.PrepareDB(ctx, t, "uploads_test",
    hosttest.WithDatabasePathFilesMigration("db/migrations"),
)
t.Cleanup(func() { cleanup(context.Background()) })
```

The integration helpers read the same `TEST_PSQL_*` environment variables used
by the existing site integration tests:

- `TEST_PSQL_ADDRESS` / `TEST_PSQL_ADDRESS_LOCAL`;
- `TEST_PSQL_PORT` / `TEST_PSQL_PORT_LOCAL`;
- `TEST_PSQL_USERNAME`;
- `TEST_PSQL_PASSWORD`;
- `TEST_PSQL_DATABASENAME`;
- `TEST_PSQL_SSL_MODE`.

These helpers are not available in normal builds, so host runtime code must not
depend on them. The external consumer probe compiles both normal and
`-tags integration` test modules to keep the split verified.

## Boundary Checks

Run the import policy against host repositories:

```bash
go run ./cmd/importpolicy --repo-root .. --consumers site/backend,goadmin,site/fixtures/second-go-host
```

Runtime host code uses `gouploads/host`. MySQL and SQLite hosts may also import
`gouploads/backends/sqluploads` from the optional backend module. Test files and packages
under `tests` or `testsupport` may import `gouploads/hosttest`. Deep
`gouploads` imports in host runtime or test code are a boundary regression.
Requested consumer roots are required to exist so the check cannot pass after a
bad `--repo-root` or stale consumer path.
The external consumer probe checks both normal and `-tags integration` builds
so integration-only host test helpers stay part of the verified contract.
`hosttest` owns its public database helper types directly; host consumers
should not import `domain/files/tests`.

Identity, notification and HTTP-client migration is documented in
[Standalone uploads](standalone-uploads.md#identity-and-notification-migration).

## Opt-in audio originals

`host.FileTypeAudio` has stable numeric ID 7 and string name `audio`; existing
IDs 0–6 are unchanged. `ListFilters.FileType` accepts `audio`, `7`, or `audio/`.
No database enum migration is required. Register a named `host.UploadStrategy`
on the existing handler to opt in; keep object authorization in `CanUpload`.
For example, a dedicated recording strategy can return:

```go
&host.FileUploadConfig{
    MaxFileSize: 50 * 1024 * 1024,
    AllowedExtensions: []string{".mp3", ".wav", ".m4a", ".mp4"},
    AllowedMimeTypes: map[string][]string{
        ".mp3": {"audio/mpeg"},
        ".wav": {"audio/wav"},
        ".m4a": {"audio/mp4"},
        ".mp4": {"video/mp4"},
    },
}
```

The 50 MiB limit is this host strategy's choice, not a new global default.
Configure transport body/TUS limits consistently and preserve other strategies.
The original runtime accepts only an explicit matching extension/MIME policy.
Canonical stored and delivered MIME types are `audio/mpeg`, `audio/wav`, and `audio/mp4`,
with deterministic `.mp3`, `.wav`, and `.m4a` final object suffixes. The original bytes,
size and SHA-256 are retained in the sole `main` artifact. Browser MIME metadata
is not trusted; reader, multipart, stored/TUS completion and finalization inspect
content using one shared bounded sniffer. Tagged/untagged Layer III MP3 and RIFF
WAVE are recognized. An opt-in `.m4a` is recognized from a complete supported ISO BMFF `ftyp` box; the name and explicit allowed MIME distinguish it from MP4 video. When both audio and video are allowed and the bytes match video, video takes precedence to preserve existing policies. This identifies the container, not its codecs or tracks.

Supported aliases are `audio/mp3`, `audio/x-mp3`, `audio/mpeg3`,
`audio/x-mpeg-3`, `audio/wave`, `audio/x-wav`, `audio/vnd.wave`, `audio/m4a`, `audio/x-m4a`, and `audio/x-mp4`. Aliases must
still agree with the detected format. Truncated headers/container declarations,
wrong extensions and mismatched MIME are rejected. The first MP3 frame after
ID3 metadata is checked within the shared 1 MiB header-inspection budget;
metadata that cannot fit that bounded inspection is rejected. Every inspected
byte is replayed into the original storage path. Format sniffing is not full
audio decoding or malware scanning; optional content scanning remains separate.

Audio currently requires `ProcessingOriginalOnly`. In `ProcessingMediaResizer`,
reader/multipart audio fails before staging and stored audio fails before
metadata or queue writes, even with `SkipResizer=true`. No image/video resize
job is emitted. Run an original-only runtime for recording strategies rather
than disabling an existing host's image/video pipeline silently.

### Durable media admission

The media dispatch worker persists the accepted logical job ID and reconciles
GET status through the existing outbox registration, including terminal failure
and missed success callbacks. All client workers must understand the polling
continuation payload before new producers run. See [media admission and
cutover](media-admission.md) for key scope, signed-source TTL, failure semantics,
intentional reprocessing, and migration requirements.

## Read-only lifecycle diagnostics

Use `host.DiagnoseFile(ctx, runtime.Files, fileID)` after host authorization.
`host.FileDiagnosticReader` is satisfied by `*host.FileRepo`; its
`GetFileLifecycle` method reads retained lifecycle evidence without write locks
or storage calls. Results preserve unknown and unavailable observations. No
job-state source or recovery action is inferred from upload metadata. See
[the state contract and sequenced recovery roadmap](file-diagnostics.md).

### Deletion-retention inventory

`host.InspectDeletionRetention(ctx, runtime.Files, completedBefore)` exposes
aggregate counts, actual `created_at`/`completed_at` timestamps and labelled
payload JSON-text byte estimates. Authorize the entire repository scope before
calling; the default FileRepo inventories all retained plans in its database
scope. A nil cutoff omits the what-if projection; a supplied cutoff uses strict
`completed_at < cutoff` with known ages. Unavailable evidence is never a healthy
empty result. There is no retention default or mutation. See
[the inventory contract and compatibility requirements](deletion-retention-inventory.md).

## Service-owned reader uploads (next minor release)

A trusted host may set `host.ReaderRequest.Service` to
`&host.ServicePrincipal{SiteID: siteUUID, ClientID: authenticatedClientID}` when
calling its existing `UploadService.UploadReader` (or validated `UploadStored`).
Do not fabricate an admin, user ID, or user UUID. The service principal excludes
all human identity fields and `DeletedID`; it requires a nonzero site UUID,
nonempty bounded client ID, valid object type, and positive host object ID.
There is no new HTTP route or authorization bypass. Authenticate the service and
authorize its site/object in the host before constructing the request; do not
bind this principal from untrusted upload metadata. Object IDs must identify
host-owned records unambiguously across sites.

The upload uses the same staging, policy/scanning, configured processing mode,
media-resizer/finalizer, transaction and outbox as human uploads. Human storage
and validation are unchanged. Service records have NULL `user_id`/`manager_id`;
pending uploader metadata uses `host.UserTypeService`. `FileData.Service`
retains the site/client provenance after transient uploader metadata is cleared
on completion. This is additive JSON metadata, requiring no schema migration.
Deploy the updated consumers/workers before producing service uploads.

Use a server-issued immutable generation UUID as `FinalizationKey` for retryable
admission. Existing durable finalization binds it to site/client and the existing
object/name/size tuple; a different principal conflicts before another staging
write. Human binding hashes are unchanged. The key is not a content digest:
the host must preserve the same immutable original and generation when retrying.
An empty key retains ordinary non-idempotent reader admission.

Service `AfterJobs` require an explicit job name and custom immutable payload,
and cannot set `UserID`. Successful finalization atomically enqueues these jobs;
replayed finalization does not enqueue them again. Outbox delivery remains
at-least-once: host handlers must validate site/client, file ID, object binding
and generation against durable host records, and use an idempotent/CAS update
before changing native image/preset/cache state. Do not overwrite unrelated
content from a late callback. Failures remain observable through persisted
uploader state and the existing lifecycle diagnostics. User event publishers
receive no service upload notifications, including after-process callbacks.
Service domain notifications, if needed, belong in the host's explicit outbox
handler, not in a synthetic user WebSocket channel.

## Supplying original-upload persistence

`host.NewOriginalRuntime` remains the PostgreSQL integration and retains its
existing concrete file repository. To supply application-owned persistence,
use `host.NewOriginalRuntimeWithPersistence` and implement
`host.OriginalFilePersistence`, `host.TransactionRunner` and
`host.UploadOutbox`. All three must share one transaction: uploading file
metadata, enqueueing the finalizer, and recording the finalization key are not
separate writes. Implementations must preserve idempotent replay, row
serialization, primary-file exclusivity and delete-plan durability.

For local storage, the default TUS spool remains file-backed. A caller using
S3 with custom persistence must provide a durable TUS store that agrees with the
repository on finalization keys, time-limited claims and cleanup. The
constructor does not migrate databases, run workers, or make the shipped
PostgreSQL repositories portable by itself.

### Finalization time in after-jobs

For an after-job generated by the upload finalizer, `host.AfterProcessPayload.FinalizedAt`
is the server time captured when the finalizer prepares the jobs. The file
metadata and jobs commit together. Every default envelope from that
finalization carries the same time, which does not change if the file is
edited later. It is not the upload start time or a database commit timestamp.

Existing envelopes and envelopes from other producers may omit it. A
host-supplied `FileEventAfterJob.Payload` is passed through byte-for-byte; it is
not modified by the finalizer. Host-supplied `Meta` does not set the top-level
`finalizedAt` field.

### Streaming finalization on one host

When the final disk can block a writer long enough to affect other requests,
call `StorageConfig.EnableStreamingOriginals(timeout)` before building the
original-only runtime. All consumers of the upload queue must mount the same
persistent **local** spool and deploy support for this option before enabling
it. File locks serialize original copies across processes on that filesystem.
The worker copies outside a write transaction and validates the current file
again before committing metadata and the follow-up jobs. The copy timeout is
independent of the queue lease and the process shutdown timeout.
