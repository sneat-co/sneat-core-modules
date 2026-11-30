package models4notificator

import (
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

const NotificatorUsersCollection = "users"

type NotificatorUserDbo struct {
	Extensions map[string]SubjectsByType `json:"extensions" firestore:"extensions"`

	// EarliestSendAt defaults to the current time stamp if it has records and all records have empty `NotBefore`
	EarliestSendAt time.Time `json:"earliestSendAt,omitempty" firestore:"earliestSendAt,omitempty"`
}

type SubjectsByType = map[string]Subjects
type Subjects = map[string]Subject
type Subject = map[string]*NotificationEvent

type NotificationEvent struct {
	// Status is the event-level delivery status. It remains the authoritative,
	// backward-compatible status field: old stored NotificationEvent docs have
	// only this field (no Deliveries), and it stays readable/writable exactly as
	// before. The per-channel Deliveries map (below) generalizes it (design §2.4)
	// without removing it.
	Status const4notificator.NotificationStatus `json:"status" firestore:"status"`
	with.CreatedAtField

	// CreatedOn has format "<bot_id>@telegram"
	CreatedOn string `json:"createdOn" firestore:"createdOn"`

	// NotBefore specifies the earliest time the notification can be sent. It is optional and may be omitted if not set.
	NotBefore time.Time `json:"notBefore,omitempty" firestore:"notBefore,omitempty"`

	// Error represents details about a notification error, including type, message, and optional stack trace or timestamp.
	Error *NotificationError `json:"error,omitempty" firestore:"error,omitempty"`

	// Attempt indicates the number of attempts made to send a notification. It can be omitted if not set.
	Attempt int `json:"attempt,omitempty" firestore:"attempt,omitempty"`

	// Params carries the structured render parameters supplied by the caller of
	// Notify (design §2.1/§2.2). They are persisted with the event so the async
	// render step (which runs later, off the Cloud Tasks queue) can build the
	// per-channel message from the same data the triggering event carried. It is
	// additive and omitempty: events created before this field existed simply have
	// no Params, and renderers that don't use Params are unaffected.
	Params map[string]any `json:"params,omitempty" firestore:"params,omitempty"`

	// SpaceID records that this per-user event originated from a space-scoped
	// Notification (design §2.6). It is set only for the space fan-out (empty for
	// user-level notifications) and is used solely to route the in-app inbox write
	// to /spaces/{spaceID}/notifications instead of /users/{userID}/notifications.
	// Additive + omitempty: pre-existing events and all non-in-app channels are
	// unaffected by its presence.
	SpaceID string `json:"spaceID,omitempty" firestore:"spaceID,omitempty"`

	// Deliveries records per-channel delivery state (design §2.4), so the same
	// event can be independently Sent on one channel and Error on another. It is
	// additive and omitempty: documents written before this field existed simply
	// have no Deliveries, and the legacy Status field above still tells the
	// event-level outcome.
	Deliveries map[const4notificator.ChannelID]*DeliveryAttempt `json:"deliveries,omitempty" firestore:"deliveries,omitempty"`
}

// DeliveryAttempt is the per-channel delivery record (design §2.4). It reuses the
// existing NotificationStatus enum and NotificationError type verbatim.
type DeliveryAttempt struct {
	// Status reuses the Delayed|Queued|Sending|Sent|Error enum verbatim.
	Status const4notificator.NotificationStatus `json:"status" firestore:"status"`

	// Attempt counts delivery attempts on this channel.
	Attempt int `json:"attempt,omitempty" firestore:"attempt,omitempty"`

	// Error holds the last error on this channel, if any.
	Error *NotificationError `json:"error,omitempty" firestore:"error,omitempty"`

	// Receipt is the provider message ID (SES/Telegram message ID, ...).
	Receipt string `json:"receipt,omitempty" firestore:"receipt,omitempty"`

	// Permanent is true when the last Error was a permanent failure that
	// advanced the fallback chain (vs. a transient one left for Cloud Tasks).
	Permanent bool `json:"permanent,omitempty" firestore:"permanent,omitempty"`
}

type NotificationError struct {
	with.CreatedAtField
	LastAt     time.Time `json:"lastAt,omitempty" firestore:"lastAt,omitempty"`
	Type       string    `json:"type" firestore:"type"`
	Message    string    `json:"message" firestore:"message"`
	StackTrace string    `json:"stackTrace,omitempty" firestore:"stackTrace,omitempty"`
}

func (v *NotificationError) Validate() error {
	if v.Type == "" {
		return validation.NewErrRecordIsMissingRequiredField("type")
	}
	if v.Message == "" {
		return validation.NewErrRecordIsMissingRequiredField("message")
	}
	if !v.LastAt.IsZero() && v.LastAt.Before(v.CreatedAt) {
		return validation.NewErrBadRecordFieldValue("lastAt", "expected to be greater or equal to createdAt field")
	}
	return v.CreatedAtField.Validate()
}

func (v *NotificationEvent) Validate() error {
	if v.Status == "" {
		return validation.NewErrRecordIsMissingRequiredField("status")
	}
	if v.CreatedOn == "" {
		return validation.NewErrRecordIsMissingRequiredField("createdOn")
	}
	if v.Error != nil {
		if err := v.Error.Validate(); err != nil {
			return err
		}
	}
	return v.CreatedAtField.Validate()
}

func (v *NotificatorUserDbo) UpdateEarliestSendAt() []update.Update {
	if len(v.Extensions) == 0 {
		if v.EarliestSendAt.IsZero() {
			v.EarliestSendAt = time.Now()
			return []update.Update{
				update.ByFieldName("earliestSendAt", time.Now()),
			}
		}
		return []update.Update{}
	}
	v.EarliestSendAt = time.Time{}
	for _, subjectsByType := range v.Extensions {
		for _, subjects := range subjectsByType {
			for _, subject := range subjects {
				for _, event := range subject {
					if event.Status == const4notificator.NotificationStatusQueued &&
						!event.NotBefore.IsZero() &&
						(v.EarliestSendAt.IsZero() || event.NotBefore.Before(v.EarliestSendAt)) {
						v.EarliestSendAt = event.NotBefore
					}
				}
			}
		}
	}
	return []update.Update{
		update.ByFieldName("earliestSendAt", v.EarliestSendAt),
	}
}
func (v *NotificatorUserDbo) Validate() error {
	if len(v.Extensions) == 0 {
		if !v.EarliestSendAt.IsZero() {
			return validation.NewErrBadRecordFieldValue("earliestSendAt", "should be set to zero if no subjects")
		}
		return nil
	}
	for ext, subjectsByType := range v.Extensions {
		if strings.TrimSpace(ext) == "" {
			return validation.NewErrBadRecordFieldValue("extensions", "has empty key")
		}
		if len(subjectsByType) == 0 {
			return validation.NewErrBadRecordFieldValue("extensions."+ext, "must contain at least one type")
		}
		for subjType, subjects := range subjectsByType {
			if strings.TrimSpace(subjType) == "" {
				return validation.NewErrBadRecordFieldValue("extensions"+ext, "has empty key")
			}
			if len(subjects) == 0 {
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("extensions.%s.%s", ext, subjType), "must contain at least one subject")
			}
			for subjID, subject := range subjects {
				if strings.TrimSpace(subjID) == "" {
					return validation.NewErrBadRecordFieldValue(fmt.Sprintf("extensions.%s.%s", ext, subjType), "has empty key")
				}
				for eventID, event := range subject {
					if strings.TrimSpace(eventID) == "" {
						return validation.NewErrBadRecordFieldValue(fmt.Sprintf("extensions.%s.%s.%s", ext, subjType, subjID), "has empty key")
					}
					if err := event.Validate(); err != nil {
						return validation.NewErrBadRecordFieldValue(fmt.Sprintf("extensions.%s.%s.%s", ext, subjType, subjID), err.Error())
					}
				}
			}
		}
	}
	if v.EarliestSendAt.IsZero() {
		v.EarliestSendAt = time.Now()
	}
	return nil
}
