package facade4notificator

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/bots-go-framework/bots-api-telegram/tgbotapi"
	"github.com/bots-go-framework/bots-fw-telegram/telegram"
	"github.com/bots-go-framework/bots-fw/botsfw"
	"github.com/bots-go-framework/bots-fw/botsfwconst"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-bots/platform/botsettings"
	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/delayers4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/entries4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/extensions4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/prefs4notificator"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-translations/trans"
	"github.com/strongo/i18n"
	"github.com/strongo/logus"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

func SendUserNotifications(ctx context.Context, userID string) (notificatorUser entries4notificator.NotificatorUserEntry, err error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return notificatorUser, err
	}
	return service.SendUserNotifications(ctx, userID)
}

// SendUserNotifications queues pending notifications using the service DB.
func (s *Service) SendUserNotifications(ctx context.Context, userID string) (notificatorUser entries4notificator.NotificatorUserEntry, err error) {
	notificatorUser = entries4notificator.NewNotificatorUserEntry(userID)

	err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		if err = tx.Get(ctx, notificatorUser.Record); err != nil {
			if record.IsNotFound(err) {
				logus.Infof(ctx, "notificatorUser.Record{ID=%s} does not exists, nothing to send", userID)
				err = nil
			}
			return err
		}

		// Prune finished events in the same read-write transaction and the same write:
		// no extra read or write (approved option A, 35 days, cap 300).
		updates := pruneFinishedEvents(notificatorUser.Data.Extensions, time.Now())
		var delay = time.Second
		now := time.Now().Add(time.Second)
		for extID, subjectsByType := range notificatorUser.Data.Extensions {
			delay += 100 * time.Millisecond
			for subjType, subjects := range subjectsByType {
				for subjID, subject := range subjects {
					for eventID, event := range subject {
						if !event.NotBefore.IsZero() && event.NotBefore.After(now) {
							logus.Debugf(ctx, "not sending notification for %s.%s.%s.%s as NotBefore=%s is after now=%s", extID, subjType, subjID, eventID, event.NotBefore.Format(time.DateTime), now.Format(time.DateTime))
							continue
						}
						if event.Status == const4notificator.NotificationStatusDelayed || event.Status == const4notificator.NotificationStatusQueued {
							if err = delayers4notificator.DelaySendUserNotification(ctx, delay, userID, extID, subjType, subjID, eventID); err != nil {
								// Roll back queue-state updates and let this parent task retry.
								// Already scheduled children retain the same event identity;
								// their transactional delivery status gate handles duplicates.
								return fmt.Errorf("schedule pending user notification: %w", err)
							}
							updates = append(updates, setEventStatus(event, const4notificator.NotificationStatusQueued,
								extensions4notificator.UserNotificationArgs{
									ExtID:    extID,
									SubjType: subjType,
									SubjID:   subjID,
									EventID:  eventID,
								},
								nil,
							)...)
						}
					}
				}
			}
		}
		updates = append(updates, notificatorUser.Data.UpdateEarliestSendAt()...)
		if len(updates) > 0 {
			if err = tx.Update(ctx, notificatorUser.Key, updates); err != nil {
				return fmt.Errorf("failed to update notificatorUser's queued notifciations to status=sending: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return
	}
	return
}

func getEvent(
	ctx context.Context, tx dal.ReadSession, notificatorUser entries4notificator.NotificatorUserEntry,
	args extensions4notificator.UserNotificationArgs,
) (event *models4notificator.NotificationEvent, err error) {
	if err = tx.Get(ctx, notificatorUser.Record); err != nil {
		return
	}
	subjectsByType := notificatorUser.Data.Extensions[args.ExtID]
	if subjectsByType == nil {
		err = fmt.Errorf("%w: extensions.%s", record.ErrRecordNotFound, args.ExtID)
		return
	}
	subjects := subjectsByType[args.SubjType]
	if subjects == nil {
		err = fmt.Errorf("%w: extensions.%s.%s", record.ErrRecordNotFound, args.ExtID, args.SubjType)
		return
	}
	subject := subjects[args.SubjID]
	if subject == nil {
		err = fmt.Errorf("%w: extensions.%s.%s.%s", record.ErrRecordNotFound, args.ExtID, args.SubjType, args.SubjID)
		return
	}
	event = subject[args.EventID]
	if event == nil {
		err = fmt.Errorf("%w: extensions.%s.%s.%s.%s", record.ErrRecordNotFound, args.ExtID, args.SubjType, args.SubjID, args.EventID)
		return
	}
	return
}

var errUnexpectedStatus = errors.New("unexpected status")

func setEventStatusTx(
	ctx context.Context,
	db dal.DB,
	userID string,
	args extensions4notificator.UserNotificationArgs,
	status, expectedStatus const4notificator.NotificationStatus,
	notificationErr *models4notificator.NotificationError,
) (
	notificatorUser entries4notificator.NotificatorUserEntry, err error,
) {
	logus.Debugf(ctx, "changing notification status to %s for userID=%s, args=%+v", status, userID, args)

	notificatorUser = entries4notificator.NewNotificatorUserEntry(userID)

	var hasChanged bool

	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		var event *models4notificator.NotificationEvent
		if event, err = getEvent(ctx, tx, notificatorUser, args); err != nil {
			return
		}
		if event.Status == status {
			return
		}
		if event.Status != expectedStatus {
			err = fmt.Errorf("can not update event as it has %w: %s", errUnexpectedStatus, event.Status)
			return
		}
		if updates := setEventStatus(event, status, args, notificationErr); len(updates) > 0 {
			if err = notificatorUser.Data.Validate(); err != nil {
				err = fmt.Errorf("notificatorUser is invalid before updateing status: %w", err)
				return
			}
			if err = tx.Update(ctx, notificatorUser.Key, updates); err != nil {
				return
			}
			hasChanged = true
		}
		return
	})
	if err == nil {
		if hasChanged {
			logus.Infof(ctx, "notification status set to %s for userID=%s, args=%+v", status, userID, args)
		} else {
			logus.Infof(ctx, "notification status already set to %s for userID=%s, args=%+v", status, userID, args)
		}
	}
	return
}

func setEventStatus(
	event *models4notificator.NotificationEvent,
	status const4notificator.NotificationStatus,
	args extensions4notificator.UserNotificationArgs,
	notificationErr *models4notificator.NotificationError,
) (updates []update.Update) {
	if notificationErr != nil {
		if event.Error == nil {
			event.Error = notificationErr
			updates = append(updates, update.ByFieldPath(args.ErrorFieldPath(), notificationErr))
		} else {
			neOld := event.Error
			neNew := notificationErr
			neOld.CreatedAt = time.Time{}
			neNew.CreatedAt = time.Time{}
			if neOld == neNew {
				event.Error.LastAt = time.Now()
				updates = append(updates, update.ByFieldPath(append(args.ErrorFieldPath(), "lastAt"), event.Error.LastAt))
			} else {
				event.Error = notificationErr
				updates = append(updates, update.ByFieldPath(args.ErrorFieldPath(), notificationErr))
			}
		}
	}
	if status == event.Status {
		return
	}
	updates = append(updates, update.ByFieldPath(
		args.StatusFieldPath(),
		status,
	))
	if status == const4notificator.NotificationStatusSending {
		event.Attempt += 1
		updates = append(updates, update.ByFieldPath(args.AttemptFieldPath(), event.Attempt))
	}
	return updates
}

func SendUserNotification(
	ctx context.Context,
	userID string,
	args extensions4notificator.UserNotificationArgs,
) (
	notificatorUser entries4notificator.NotificatorUserEntry,
	err error,
) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return notificatorUser, err
	}
	return service.SendUserNotification(ctx, userID, args)
}

// SendUserNotification delivers one queued notification using the service DB.
func (s *Service) SendUserNotification(
	ctx context.Context,
	userID string,
	args extensions4notificator.UserNotificationArgs,
) (
	notificatorUser entries4notificator.NotificatorUserEntry,
	err error,
) {
	notificatorUser = entries4notificator.NewNotificatorUserEntry(userID)

	var event *models4notificator.NotificationEvent

	var okToSend bool

	err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		if event, err = getEvent(ctx, tx, notificatorUser, args); err != nil {
			return
		}

		switch event.Status {
		case const4notificator.NotificationStatusSending:
			logus.Infof(ctx, "notification event '%s' is already being send for userID=%s", args.String(), userID)
			return
		case const4notificator.NotificationStatusSent:
			logus.Infof(ctx, "notification event '%s' is already has been sent for userID=%s", args.String(), userID)
			return
		case const4notificator.NotificationStatusDelayed:
			logus.Warningf(ctx, "notification event '%s' is in 'delayed' status for userID=%s so will bot be sent", args.String(), userID)
			return
		case const4notificator.NotificationStatusQueued: // Expected correct status
			okToSend = true
			updates := setEventStatus(event, const4notificator.NotificationStatusSending, args, nil)
			if len(updates) > 0 {
				if err = notificatorUser.Data.Validate(); err != nil {
					return
				}
				if err = tx.Update(ctx, notificatorUser.Key, updates); err != nil {
					return fmt.Errorf("failed to update notificatorUser's queued notification event status to 'sending': %w", err)
				}
			}
		default:
			logus.Errorf(ctx, "event '%s' has unexpected status for userID=%s", args.String(), userID)
			return
		}

		return err
	})

	if err != nil {
		if record.IsNotFound(err) {
			logus.Infof(ctx, err.Error())
			err = nil
		}
		return
	}

	if !okToSend {
		return
	}

	if err = sendUserNotificationFunc(ctx, s, userID, args); err != nil {
		return
	}
	return
}

var sendUserNotificationFunc = func(ctx context.Context, service *Service, userID string, args extensions4notificator.UserNotificationArgs) error {
	return service.sendUserNotification(ctx, userID, args)
}

// sendUserNotification retains the package's internal compatibility entry point
// while resolving the context DB only at the boundary.
func sendUserNotification(ctx context.Context, userID string, args extensions4notificator.UserNotificationArgs) error {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return err
	}
	return service.sendUserNotification(ctx, userID, args)
}

var getUserByID = func(ctx context.Context, db dal.DB, userID string) (dbo4userus.UserEntry, error) {
	return dal4userus.GetUserByID(ctx, db, userID)
}

var getBotContext = func(ctx context.Context, platformID botsfwconst.Platform, botID string) (*botsfw.BotContext, error) {
	return botsettings.GetBotContext(ctx, platformID, botID)
}

var newBotAPI = func(token string) tgBotAPISender {
	return tgbotapi.NewBotAPI(token)
}

// tgBotAPISender abstracts tgbotapi.BotAPI.Send for testing.
type tgBotAPISender interface {
	Send(c tgbotapi.Sendable) (tgbotapi.Message, error)
}

// facadeTelegramSender builds a channels4notificator.TelegramSender bound to
// this package's existing bot-context / bot-API seams (getBotContext, newBotAPI),
// so the Telegram channel adapter reuses the exact same send path (and stays
// testable via those seams). This is the Phase-1 "wrap Telegram as adapter #1,
// zero behaviour change" step of the notifications-convergence design.
func facadeTelegramSender() *channels4notificator.TelegramSender {
	return &channels4notificator.TelegramSender{
		ResolveBotToken: func(ctx context.Context, botID string) (string, error) {
			botContext, err := getBotContext(ctx, telegram.PlatformID, botID)
			if err != nil {
				return "", err
			}
			return botContext.BotSettings.Token, nil
		},
		NewAPI: func(token string) channels4notificator.TelegramAPI {
			return newBotAPI(token)
		},
	}
}

// sendUserNotification delivers one queued notification event through the
// converged channel engine (design Phase 1/2): it resolves the recipient's
// addresses per channel from userus (only), renders per channel via the
// registered NotificationTypeSpec, and walks the extension's channel chain with
// permanent-vs-transient fallback semantics (channels4notificator.Deliver).
//
// For the single registered extension today (togethered, Telegram-only) the
// chain is [telegram], so behaviour is unchanged: resolve the recipient's own
// linked bot, render via its creator, send via the Telegram adapter.
func (s *Service) sendUserNotification(ctx context.Context, userID string, args extensions4notificator.UserNotificationArgs) (err error) {
	// Fable refactoring: previously this hardcoded a single dev bot for every
	// recipient (const botID = "AlextDevBot"), which silently broke
	// notifications for every user not on that one dev bot. The bot is now
	// resolved from the recipient's own linked Telegram account (resolver below),
	// and the send itself goes through the pluggable ChannelSender abstraction.

	var userEntry dbo4userus.UserEntry
	if userEntry, err = getUserByID(ctx, s.db, userID); err != nil {
		return
	}

	// --- Preferences gate (design §2.3/§2.4) ---------------------------------
	// Consult the recipient's NotificationPreferences BEFORE resolving/rendering
	// or walking the fallback chain. This is strictly additive: an absent prefs
	// doc loads as the zero value (all channels allowed, nothing muted, no quiet
	// hours), so behavior is identical to before when a user has no prefs.
	//
	// This runs per-recipient inside the async worker: each recipient is its own
	// Cloud Tasks task (Notify fans out one AddNotification per user), so a
	// fully-muted recipient here never affects sibling recipients — it just
	// returns nil for its own task.
	prefs, prefsErr := getPreferencesFunc(ctx, s.db, userID)
	if prefsErr != nil {
		// Preferences must never break delivery: on a load error fall back to the
		// zero value (all-allowed) so the notification is not lost.
		logus.Warningf(ctx, "failed to load notification preferences for userID=%s (proceeding as all-allowed): %v", userID, prefsErr)
		prefs = prefs4notificator.NotificationPreferences{}
	}

	// Per-type mute: the recipient silenced this notification type entirely.
	if prefs.IsMuted(args.ExtID, args.SubjType, args.EventID) {
		logus.Infof(ctx, "notification muted by user preferences for userID=%s, args=%s", userID, args.String())
		return markNotificationMuted(ctx, s.db, userID, args, "type muted by user preferences")
	}

	// Quiet hours: DEFER (not drop) to the window's end via the existing Cloud
	// Tasks delay path. Reset the event back to Queued and re-enqueue with a delay
	// so the deferred run re-passes the SendUserNotification status gate.
	if deferNow, until := prefs.QuietHoursDeferral(time.Now()); deferNow {
		return deferNotificationForQuietHours(ctx, s.db, userID, args, until)
	}

	// Load the persisted render Params for this event so the async render step
	// (design §2.2) can build the per-channel message from the same structured
	// data the triggering Notify call carried. Best-effort: a missing/empty
	// Params is normal for legacy events and renderers that don't use them.
	var params map[string]any
	var eventSpaceID string
	{
		nu := entries4notificator.NewNotificatorUserEntry(userID)
		if event, gErr := getEvent(ctx, s.db, nu, args); gErr == nil && event != nil {
			params = event.Params
			// eventSpaceID (design §2.6) is set only when this event came from a
			// space-scoped fan-out; the in-app channel uses it to route the inbox
			// write to the space path. Empty means user-level.
			eventSpaceID = event.SpaceID
		}
	}

	// resolve maps a channel to the recipient's resolved address, sourced ONLY
	// from userus.UserDbo (design §2.3 decision). ok=false skips the channel;
	// a non-nil error is a hard failure (e.g. a malformed stored account).
	resolve := func(ch const4notificator.ChannelID) (channels4notificator.RecipientAddress, bool, error) {
		switch ch {
		case const4notificator.ChannelTelegram:
			// Resolve the recipient's own linked Telegram account(s). AccountKey.App
			// carries the bot ID the account was linked through, so the bot to send
			// from is the recipient's own bot, never a constant.
			accounts, aErr := userEntry.Data.GetAccounts(string(telegram.PlatformID))
			if aErr != nil {
				return channels4notificator.RecipientAddress{}, false, aErr
			}
			if len(accounts) == 0 {
				return channels4notificator.RecipientAddress{}, false, nil // no linked telegram: skip
			}
			ua := preferredTelegramAccount(args.ExtID, accounts)
			chatID, pErr := strconv.ParseInt(ua.ID, 10, 64)
			if pErr != nil {
				return channels4notificator.RecipientAddress{}, false, fmt.Errorf("failed to parse user account ID as int (uaID=%s): %w", ua.ID, pErr)
			}
			return channels4notificator.RecipientAddress{
				Channel: ch, BotID: ua.App, ChatID: chatID,
			}, true, nil
		case const4notificator.ChannelEmail:
			if userEntry.Data.Email == "" {
				return channels4notificator.RecipientAddress{}, false, nil // no email: skip
			}
			return channels4notificator.RecipientAddress{Channel: ch, Address: userEntry.Data.Email}, true, nil
		case const4notificator.ChannelInApp:
			// In-app "address" is the recipient scope + the source notification
			// identity (design §2.4/§2.6). It always resolves (we write our own
			// Firestore inbox doc, no external account needed): a space-scoped event
			// (eventSpaceID set) routes to /spaces/{spaceID}/notifications, otherwise
			// to /users/{userID}/notifications. This case is inert until an extension
			// lists ChannelInApp in its chain, so it changes no existing delivery.
			return channels4notificator.RecipientAddress{
				Channel:     ch,
				UserID:      userID,
				SpaceID:     eventSpaceID,
				Extension:   args.ExtID,
				SubjectKind: args.SubjType,
				SubjectID:   args.SubjID,
				EventID:     args.EventID,
			}, true, nil
		default:
			// No address source for other channels yet (push/sms have their own
			// resolution; unknown channels are skipped).
			return channels4notificator.RecipientAddress{}, false, nil
		}
	}

	// Resolve the recipient's translator from their preferred locale so renderers
	// can localize the message (design §2.5). Fall back to en-UK when the user has
	// no (or an unrecognized) preferred locale — GetLocaleByCode5 panics on an
	// unknown code, so guard with LocalesByCode5 first.
	recipientLocale := userEntry.Data.GetPreferredLocale()
	if _, ok := i18n.LocalesByCode5[recipientLocale]; !ok {
		recipientLocale = i18n.LocaleCodeEnUK
	}
	translator := i18n.NewSingleMapTranslator(
		i18n.GetLocaleByCode5(recipientLocale),
		i18n.NewMapTranslator(ctx, i18n.LocaleCodeEnUK, trans.TRANS),
	)

	render := func(ch const4notificator.ChannelID, addr channels4notificator.RecipientAddress) (channels4notificator.RenderedMessage, error) {
		return extensions4notificator.Render(ctx, ch, extensions4notificator.RenderContext{
			BotID:      addr.BotID,
			UserID:     userID,
			Args:       args,
			Params:     params,
			Translator: translator,
		})
	}

	getSender := func(ch const4notificator.ChannelID) (channels4notificator.ChannelSender, bool) {
		if ch == const4notificator.ChannelTelegram {
			return facadeTelegramSender(), true
		}
		return channels4notificator.GetSender(ch)
	}

	// In-app inbox TEE (design §5 item 7): notification-center "always copy"
	// semantics. In ADDITION to the alerting chain below, write an in-app inbox
	// doc for EVERY notification so the in-app surface (bell + list) populates.
	// The in-app channel is intentionally NOT part of any extension's chain (it is
	// FIRST-SUCCESS-WINS, so a chained in-app would fire only when alerting fails);
	// instead we tee it here. This call is strictly best-effort and additive: it
	// never errors and never touches the chain walk that follows (see teeInAppInbox).
	// It reuses the resolve/render/getSender seams and the registered InAppSender,
	// so the write is idempotent (Set-not-Add, keyed by the dedup identity): a Cloud
	// Tasks retry re-tees the SAME doc, preserving CreatedAt + read state.
	teeInAppInbox(ctx, prefs, resolve, render, getSender, userID, args)

	chain := extensions4notificator.ChannelsFor(args.ExtID)

	// Channel filtering (design §2.4): drop channels the recipient opted out of
	// before walking the fallback chain. If this leaves ZERO channels the user has
	// muted every channel for this notification — a legitimate outcome, not an
	// error: mark it muted and skip (never error, so sibling recipients are
	// unaffected).
	if filtered := prefs.FilterChannels(chain); len(filtered) != len(chain) {
		if len(filtered) == 0 {
			logus.Infof(ctx, "all channels opted out by user preferences for userID=%s, args=%s (chain=%v)", userID, args.String(), chain)
			return markNotificationMuted(ctx, s.db, userID, args, "all channels opted out by user preferences")
		}
		chain = filtered
	}

	outcomes, delivered, deliverErr := channels4notificator.Deliver(ctx, chain, resolve, render, getSender)

	// Best-effort: persist the per-channel Deliveries map (design §2.4). Never
	// fatal - the authoritative event-level Status below drives the state machine.
	recordDeliveries(ctx, s.db, userID, args, outcomes)

	if deliverErr != nil {
		// A transient per-channel error stopped delivery; mark the event Error
		// (preserving prior behaviour) and return the error so Cloud Tasks retries.
		if _, err2 := setEventStatusTx(ctx, s.db, userID, args,
			const4notificator.NotificationStatusError, const4notificator.NotificationStatusSending,
			&models4notificator.NotificationError{
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
				Type:           fmt.Sprintf("%T", deliverErr),
				Message:        deliverErr.Error(),
			},
		); err2 != nil {
			logus.Errorf(ctx, "failed to set user notification status to 'error': %v", err2)
		}
		return deliverErr
	}

	if !delivered {
		// Every channel was skipped (no address) or failed permanently. Mark the
		// event Error so it isn't stuck in 'sending' or retried for a condition
		// retrying cannot fix (e.g. recipient has no linked telegram account).
		logus.Warningf(ctx, "no deliverable channel for userID=%s, args=%s (chain=%v)", userID, args.String(), chain)
		if _, err2 := setEventStatusTx(ctx, s.db, userID, args,
			const4notificator.NotificationStatusError, const4notificator.NotificationStatusSending,
			&models4notificator.NotificationError{
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
				Type:           "no_deliverable_channel",
				Message:        fmt.Sprintf("no deliverable channel for user %s", userID),
			},
		); err2 != nil {
			logus.Errorf(ctx, "failed to set user notification status to 'error' for no deliverable channel: %v", err2)
			return err2
		}
		return nil
	}

	logus.Infof(ctx, "notification has been sent to userID=%s", userID)

	if _, err = setEventStatusTx(ctx, s.db, userID, args, const4notificator.NotificationStatusSent, const4notificator.NotificationStatusSending, nil); err != nil {
		logus.Errorf(ctx, "failed to set user notification status to %s for userID=%s, args=%+v: %s", const4notificator.NotificationStatusSent, userID, args, err)
		if !errors.Is(err, errUnexpectedStatus) {
			if err = delayers4notificator.DelaySetUserNotificationEventStatus(
				ctx, time.Second, userID, args,
				const4notificator.NotificationStatusSent, const4notificator.NotificationStatusSending,
				nil,
			); err != nil {
				logus.Errorf(ctx, "failed to queeu sending user notification event to userID=%s: %s", userID, err)
				err = nil
			} else {
				logus.Infof(ctx, "queued changing  user notification status to %s for userID=%s, args=%+v", const4notificator.NotificationStatusSent, userID, args)
			}
		}
		return
	}

	return
}

// preferredTelegramAccount returns the recipient's linked account for an
// extension. A registered extension can prefer one of its own bot profiles;
// the existing most-recently-linked account remains the fallback for every
// extension with no preference or no matching linked profile.
func preferredTelegramAccount(extID string, accounts []appuser.AccountKey) appuser.AccountKey {
	if spec, ok := extensions4notificator.GetNotificationType(extID); ok {
		for _, preferredBotID := range spec.PreferredTelegramBotIDs {
			for i := len(accounts) - 1; i >= 0; i-- {
				if accounts[i].App == preferredBotID {
					return accounts[i]
				}
			}
		}
	}
	return accounts[len(accounts)-1]
}

// teeInAppInbox writes (or idempotently updates) the recipient's in-app inbox doc
// for this notification, IN ADDITION to the alerting chain — notification-center
// "always copy" semantics (design §5 item 7). It is deliberately decoupled from the
// FIRST-SUCCESS-WINS chain walk (channels4notificator.Deliver), which is why in-app
// is never listed in any extension's DefaultChannels/FallbackChain.
//
// It is strictly best-effort and additive — it NEVER returns an error and NEVER
// mutates the alerting delivery:
//   - Skipped when the recipient opted the in-app channel out in prefs.
//   - Skipped (no error) when the type cannot render in-app (render returns an
//     error / unsupported channel), e.g. a legacy Telegram-only extension. The
//     tee degrades gracefully rather than failing.
//   - Reuses the same resolve/render/getSender seams as the chain and the
//     registered channels4notificator.InAppSender → inbox4notificator store, so the
//     write logic is NOT duplicated and the doc id is the notification's dedup
//     identity. A Cloud Tasks retry of the whole task therefore re-tees the SAME
//     doc (Set-not-Add), preserving CreatedAt + read state (no double-count).
//
// Failures are logged at warning and swallowed so the alerting chain always runs.
func teeInAppInbox(
	ctx context.Context,
	prefs prefs4notificator.NotificationPreferences,
	resolve channels4notificator.ResolveFunc,
	render channels4notificator.RenderFunc,
	getSender channels4notificator.SenderFunc,
	userID string,
	args extensions4notificator.UserNotificationArgs,
) {
	const ch = const4notificator.ChannelInApp

	// Respect the recipient's in-app opt-out (design §5 item 7). The per-type mute
	// is already handled by the caller's gate before delivery, so reaching here
	// means the type is not muted — only the in-app channel opt-out remains.
	if prefs.IsChannelDisabled(ch) {
		return
	}

	addr, ok, resolveErr := resolve(ch)
	if resolveErr != nil {
		logus.Warningf(ctx, "in-app tee: skipped, resolve failed for userID=%s, args=%s: %v", userID, args.String(), resolveErr)
		return
	}
	if !ok {
		// No in-app scope resolved (should not happen — in-app always resolves —
		// but stay defensive): skip without error.
		return
	}

	msg, renderErr := render(ch, addr)
	if renderErr != nil {
		// The type can't render in-app (e.g. a legacy Telegram-only extension whose
		// spec rejects non-telegram channels): degrade gracefully, skip the tee.
		logus.Debugf(ctx, "in-app tee: skipped, type does not render in-app for userID=%s, args=%s: %v", userID, args.String(), renderErr)
		return
	}

	sender, hasSender := getSender(ch)
	if !hasSender {
		logus.Warningf(ctx, "in-app tee: skipped, no in-app sender registered (userID=%s, args=%s)", userID, args.String())
		return
	}

	if _, sendErr := sender.Send(ctx, addr, msg); sendErr != nil {
		logus.Warningf(ctx, "in-app tee: best-effort inbox write failed for userID=%s, args=%s: %v", userID, args.String(), sendErr)
	}
}

// getPreferencesFunc is an overridable seam (like getUserByID) so tests can
// inject a recipient's NotificationPreferences without seeding a prefs doc. It
// defaults to the real dalgo-backed store; a missing doc loads as the zero value
// (all-allowed), keeping the gate additive.
var getPreferencesFunc = func(ctx context.Context, db dal.DB, userID string) (prefs4notificator.NotificationPreferences, error) {
	return prefs4notificator.GetPreferences(ctx, db, userID)
}

// markNotificationMuted records a preference-driven suppression as a terminal,
// non-error, non-retryable outcome for THIS recipient only. It returns nil so the
// recipient's Cloud Tasks task succeeds and sibling recipients in a fan-out are
// unaffected. If the status write fails it logs and still returns nil — a muted
// notification must never be retried or error the fan-out.
func markNotificationMuted(ctx context.Context, db dal.DB, userID string, args extensions4notificator.UserNotificationArgs, reason string) error {
	if _, err := setEventStatusTx(ctx, db, userID, args,
		const4notificator.NotificationStatusMuted, const4notificator.NotificationStatusSending,
		nil,
	); err != nil {
		logus.Warningf(ctx, "failed to set notification status to 'muted' for userID=%s, args=%s (%s): %v", userID, args.String(), reason, err)
	}
	return nil
}

// deferNotificationForQuietHours defers delivery to the end of the recipient's
// quiet-hours window instead of dropping it (design §2.4). It resets the event
// from Sending back to Queued and re-enqueues a delayed SendUserNotification via
// the existing Cloud Tasks delayer, so the deferred run re-passes the
// SendUserNotification status gate (which requires Queued) and re-evaluates prefs.
// Returning nil ends the current task cleanly (no retry, no sibling impact).
func deferNotificationForQuietHours(ctx context.Context, db dal.DB, userID string, args extensions4notificator.UserNotificationArgs, until time.Time) error {
	delay := time.Until(until)
	if delay <= 0 {
		// Window already closed (clock skew / edge): fall through by NOT deferring.
		// Reset nothing and let the caller proceed is not possible here, so just
		// re-enqueue with a tiny delay to re-run the gate immediately.
		delay = time.Second
	}
	// Reset Sending -> Queued so the deferred run is allowed to send.
	if _, err := setEventStatusTx(ctx, db, userID, args,
		const4notificator.NotificationStatusQueued, const4notificator.NotificationStatusSending,
		nil,
	); err != nil {
		// If we can't reset the status, do NOT swallow the notification: return the
		// error so Cloud Tasks retries the whole attempt (it stays in 'sending').
		return fmt.Errorf("quiet-hours defer: failed to reset status to queued for userID=%s, args=%s: %w", userID, args.String(), err)
	}
	if err := delayers4notificator.DelaySendUserNotification(ctx, delay, userID, args.ExtID, args.SubjType, args.SubjID, args.EventID); err != nil {
		return fmt.Errorf("quiet-hours defer: failed to re-enqueue delayed send for userID=%s, args=%s: %w", userID, args.String(), err)
	}
	logus.Infof(ctx, "deferred notification for quiet hours: userID=%s, args=%s, until=%s (delay=%s)", userID, args.String(), until.Format(time.RFC3339), delay)
	return nil
}

// recordDeliveries persists the per-channel Deliveries map for an event
// (design §2.4). It is intentionally best-effort and non-fatal: a failure to
// write the supplementary per-channel record must not fail the send, whose
// outcome is captured authoritatively by the event-level Status field.
func recordDeliveries(
	ctx context.Context,
	db dal.DB,
	userID string,
	args extensions4notificator.UserNotificationArgs,
	outcomes []channels4notificator.DeliveryOutcome,
) {
	deliveries := buildDeliveries(outcomes)
	if len(deliveries) == 0 {
		return
	}
	notificatorUser := entries4notificator.NewNotificatorUserEntry(userID)
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		event, err := getEvent(ctx, tx, notificatorUser, args)
		if err != nil {
			return err
		}
		event.Deliveries = deliveries
		return tx.Update(ctx, notificatorUser.Key, []update.Update{
			update.ByFieldPath(args.DeliveriesFieldPath(), deliveries),
		})
	}); err != nil {
		logus.Warningf(ctx, "best-effort recordDeliveries failed for userID=%s, args=%s: %v", userID, args.String(), err)
	}
}

func buildDeliveries(outcomes []channels4notificator.DeliveryOutcome) map[const4notificator.ChannelID]*models4notificator.DeliveryAttempt {
	if len(outcomes) == 0 {
		return nil
	}
	deliveries := make(map[const4notificator.ChannelID]*models4notificator.DeliveryAttempt, len(outcomes))
	now := time.Now()
	for _, o := range outcomes {
		attempt := &models4notificator.DeliveryAttempt{
			Receipt:   o.Receipt.MessageID,
			Permanent: o.Permanent,
		}
		switch {
		case o.Skipped:
			// No address for this channel: nothing attempted.
			attempt.Status = const4notificator.NotificationStatusDelayed
		case o.Err != nil:
			attempt.Status = const4notificator.NotificationStatusError
			attempt.Attempt = 1
			attempt.Error = &models4notificator.NotificationError{
				CreatedAtField: with.CreatedAtField{CreatedAt: now},
				Type:           fmt.Sprintf("%T", o.Err),
				Message:        o.Err.Error(),
			}
		default:
			attempt.Status = const4notificator.NotificationStatusSent
			attempt.Attempt = 1
		}
		deliveries[o.Channel] = attempt
	}
	return deliveries
}

func SetNotificationEventStatus(
	ctx context.Context,
	userID string, args extensions4notificator.UserNotificationArgs,
	status, expectedStatus const4notificator.NotificationStatus,
	attempt int,
	notificationError *models4notificator.NotificationError,
) (
	notificatorUser entries4notificator.NotificatorUserEntry, err error,
) {
	if err = validateSetNotificationEventStatus(userID, args, notificationError); err != nil {
		return
	}
	service, err := serviceFromContext(ctx)
	if err != nil {
		return notificatorUser, err
	}
	return service.SetNotificationEventStatus(ctx, userID, args, status, expectedStatus, attempt, notificationError)
}

// SetNotificationEventStatus changes an event status using the service DB.
func (s *Service) SetNotificationEventStatus(
	ctx context.Context,
	userID string, args extensions4notificator.UserNotificationArgs,
	status, expectedStatus const4notificator.NotificationStatus,
	attempt int,
	notificationError *models4notificator.NotificationError,
) (
	notificatorUser entries4notificator.NotificatorUserEntry, err error,
) {
	if err = validateSetNotificationEventStatus(userID, args, notificationError); err != nil {
		return
	}
	if notificatorUser, err = setEventStatusTx(ctx, s.db, userID, args, status, expectedStatus, notificationError); err != nil {
		logus.Errorf(ctx, "failed to set notification event status to '%s' for event '%s': %s':", status, args.String(), err)
		if !errors.Is(err, errUnexpectedStatus) {
			if err = delayers4notificator.DelaySetUserNotificationEventStatus(ctx, time.Duration(attempt*int(time.Second)), userID, args, status, expectedStatus, notificationError); err != nil {
				logus.Errorf(ctx, "failed to delay sending notification event status to '%s' for event '%s': %s':", status, args.String(), err)
				// err = nil -- DO NOT SET err not nil to make it retry automatically by App Engine
			}
		}
	}
	return
}

func validateSetNotificationEventStatus(
	userID string,
	args extensions4notificator.UserNotificationArgs,
	notificationError *models4notificator.NotificationError,
) (err error) {
	if userID == "" {
		return validation.NewErrRequestIsMissingRequiredField("userID")
	}
	if err = args.Validate(); err != nil {
		return
	}
	if notificationError != nil {
		if err = notificationError.Validate(); err != nil {
			return
		}
	}
	return
}
