# TEST-COVERAGE.md — facade4notificator

## Coverage metrics

| Run | Coverage % | Uncovered statements |
|-----|-----------|----------------------|
| Pre-run  | 93.2% | ~17 |
| Post-run | 97.5% | 7   |

## Seams added

No new seams were required. The following package-level var seams already existed in production code and were used in tests:

- `getDB` (`db.go`) — overridden in tests via `stubGetDBErr` / `stubGetDBWithTxErr`
- `sendUserNotificationFunc` (`send_user_notifications.go`) — overridden via `stubSendUserNotification`
- `getUserByID` (`send_user_notifications.go`) — overridden in seam-based tests
- `getBotContext` (`send_user_notifications.go`) — overridden in seam-based tests
- `newBotAPI` (`send_user_notifications.go`) — overridden via `fakeBotAPISender`

## Documented gaps

### dead — Logically unreachable conditions

**`add_notification.go:80–82`** — `EarliestSendAt.IsZero()` body in `AddNotification`

```go
if notificatorUser.Data.EarliestSendAt.IsZero() {
    delayForSendUserNotifications = time.Second  // ← never reached
}
```

*Why unreachable:* `addNotificationTx` always calls `notificatorUser.Data.Validate()` when it adds updates (which is the only way the function succeeds with meaningful data). `Validate()` contains:
```go
if v.EarliestSendAt.IsZero() {
    v.EarliestSendAt = time.Now()
}
```
So after a successful transaction `EarliestSendAt` is always non-zero, making the `IsZero()` check permanently false. Only the `else` / `else if` branches are reachable.

*Refactoring required:* Remove the `IsZero()` branch in `AddNotification` (lines 80–82) — it is dead and misleading. The three-way branch can be collapsed into two.

---

**`send_user_notifications.go:54–56`** — `IsZero() && After(now)` in `SendUserNotifications`

```go
if event.NotBefore.IsZero() && event.NotBefore.After(now) {
```

*Why unreachable:* `time.Time{}.IsZero()` is true iff the time is the zero value, and `time.Time{}.After(now)` is false for any real `now` value. Both conditions can never be simultaneously true.

*Refactoring required:* Remove the dead branch or change the condition to `!event.NotBefore.IsZero() && event.NotBefore.After(now)` (likely the intended logic).

---

### external-io — Default func var bodies require live external services

**`send_user_notifications.go:283–293`** — default implementations of `getUserByID`, `getBotContext`, `newBotAPI`

```go
var getUserByID = func(ctx context.Context, db dal.DB, userID string) (dbo4userus.UserEntry, error) {
    return dal4userus.GetUserByID(ctx, db, userID)  // ← uncovered
}
var getBotContext = func(ctx context.Context, ...) (*botsfw.BotContext, error) {
    return botsettings.GetBotContext(ctx, platformID, botID)  // ← uncovered
}
var newBotAPI = func(token string) tgBotAPISender {
    return tgbotapi.NewBotAPI(token)  // ← uncovered
}
```

*Why uncovered:* Tests always override these seam variables with stubs. The default bodies call real Firestore/Telegram infrastructure unavailable in unit tests.

*Refactoring required:* None needed — the seam pattern is correct. Covering the defaults would require integration-test infrastructure (Firestore emulator + Telegram test bot). These are covered implicitly by integration/e2e tests.

---

### bug — Dead code due to missing `Message` field in `NotificationError`

**`send_user_notifications.go:348`** — `return` after botAPI.Send error path

```go
if _, err = botAPI.Send(tgMessage); err != nil {
    if _, err2 := setEventStatusTx(ctx, db, userID, args,
        const4notificator.NotificationStatusError,
        const4notificator.NotificationStatusSending,
        &models4notificator.NotificationError{
            Type: fmt.Sprintf("%T", err),  // ← Message is missing!
        },
    ); err2 != nil {
        logus.Errorf(ctx, ...)
        return err2  // ← always reached because setEventStatusTx fails Validate()
    }
    return  // ← line 348: never reached
}
```

*Why unreachable:* `setEventStatusTx` calls `notificatorUser.Data.Validate()` which calls `event.Error.Validate()`, which requires both `Type` AND `Message` to be non-empty. The constructed `NotificationError` has only `Type` set — `Message` is empty. Therefore `Validate()` always returns an error, `err2 != nil` is always true, and the `return` at line 348 is unreachable.

*Refactoring required:* Add `Message: err.Error()` to the `NotificationError` construction at line 341–343:
```go
&models4notificator.NotificationError{
    Type:    fmt.Sprintf("%T", err),
    Message: err.Error(),  // add this
},
```
This is a bug: the `NotificationError` written to the DB will always fail validation, causing repeated retry loops instead of properly recording the send failure.
