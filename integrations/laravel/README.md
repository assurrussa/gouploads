# GoUploads TUS adapter for Laravel Go

`laraveluploads` is a thin Laravel package for GoUploads v0.15.2 and Laravel
Go v0.2.0. It does not depend on Flint. This is a review branch, not a
published Go module.

## Connect to an existing host

1. Add the usual Laravel `auth.Session[models.User]{}` to Web middleware.
2. Wrap your user's upload identity in `laraveluploads.SessionActor` and pass
   it as the context builder to `host.NewUploadHandlerWithPolicy`. The
   resolver returns a stable `host.UploadContext.UserUUID` from a trusted
   host record; also pass the existing numeric `UserID` when you use one.
   Use the same UUID already used for that account if there are existing uploads.
   A missing UUID is rejected before bytes are accepted. No identity is read
   from client fields. Keep upload and resume authorization in the GoUploads
   object policy: check the current user, owning scope and current draft status.
3. Register the existing GoUploads handler once in your Laravel options:

   ```go
   tus, err := laraveluploads.NewTUS(uploadHandler, laraveluploads.TUSOptions{})
   if err != nil {
       return err
   }
   opts.Packages = append(opts.Packages, tus)
   ```

   By default, TUS is mounted under `/uploads/tus`. Set `Prefix` to choose
   another literal route prefix and `BodyLimit` for the per-request limit.
   Laravel Web middleware (including CSRF) stays in place. A browser client
   sends the native CSRF token on state-changing requests and retains the
   upload URL to resume with HEAD and PATCH after login. The package does
   not mount file listing, reads, deletion or multipart routes.

Migration execution, persistent storage, and startup/shutdown of the Outbox
worker remain explicit. Keep GoUploads' transactional Outbox for finalization:
Laravel Go v0.2.0 queue dispatch after commit is not a replacement for adding
the file and its job in the same transaction. Draft creation, publishing and
private file delivery are owned by the application. The demo's test-only
login is not a production endpoint.

## Acceptance example

`examples/laravel-draft` uses a real loopback HTTP server, PostgreSQL, local
storage, and the genuine GoUploads Outbox worker. Use Go 1.27.4 and an
isolated role permitted to create and drop the example database. Tests only
drop their own uniquely named DB; the three migration ledgers are separate.

```sh
export LARAVEL_UPLOAD_TEST_POSTGRES='postgres://test:test@127.0.0.1:5432/postgres?sslmode=disable'
go test -v -count=1 ./...
go test -v -count=1 -modfile=outbox17.mod ./...
```

Both graphs exercise the same main scenario with native cookie and database
sessions. In the database-session variant Laravel invalidates a live session,
rejects its previous cookie, and a fresh login to the same user resumes from
the same URL and offset. A different account and a user who no longer has
access to the draft cannot resume. The worker can be restarted after enqueue,
and Laravel serves only an authorized file, including byte ranges. Publishing
keeps the same row ID and attachment key. The example does not assert S3,
browser-side retry logic, multi-instance behavior, or an in-place upgrade of
an existing Outbox database.
