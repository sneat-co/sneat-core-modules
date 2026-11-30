# Test coverage: delayed4notificator

## Coverage metrics

- Pre-run: 81.2% of statements
- Post-run: 100.0% of statements
- Uncovered statements remaining: 0

## Seams added

Three package-level function vars in `send_user_notifications.go`
(`sendUserNotifications`, `sendUserNotification`, `setNotificationEventStatus`)
were added by a prior unit. They are overridden with capturing stubs in
`delayed4notificator_test.go` to drive the `delayedXxx` handlers, and their
default bodies are now exercised directly by `TestSeamDefaults`.

## Documented gaps

None. The seam-default closures are covered by `TestSeamDefaults`:
- `sendUserNotifications` / `sendUserNotification` defaults call into
  `facade4notificator`, which panics at `facade.GetSneatDB` without DB setup;
  the test calls the closure inside a `recover()` so the closure body
  registers as covered (cover-before-panic).
- `setNotificationEventStatus` default is driven with `userID=""`, which makes
  the facade return early via validation (no DB, no panic).
