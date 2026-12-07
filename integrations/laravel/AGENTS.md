# Laravel Go + GoUploads adapter

- Mission: make existing GoUploads resumable upload usable in a Laravel Go host without Flint.
- Primary scenario: authenticate in Laravel, start an upload to an authorized draft, renew the
  session, resume the same upload URL, and let the existing Outbox worker finalize it.
- Laravel owns sessions, CSRF, authorization policy, file delivery, and draft publication.
  GoUploads owns TUS storage and durable finalization. The adapter only wires routes and actors.
- No implicit migrations, workers, queue replacement, UUID allocation, or draft creation.
- Run the PostgreSQL example test against both supported dependency graphs before reporting
  readiness. Exercise authorization, session renewal, restored offsets, and real finalization.
- Review the adapter on its own branch. No changes to the core library or Flint.
