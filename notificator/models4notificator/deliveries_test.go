package models4notificator

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/strongo/strongoapp/with"
)

// TestNotificationEvent_BackCompat_OldShapeDoc proves an old-shape stored
// NotificationEvent (single "status" field, no "deliveries") still unmarshals,
// keeps its legacy Status readable, and yields a nil Deliveries map — i.e. the
// new per-channel field is purely additive.
func TestNotificationEvent_BackCompat_OldShapeDoc(t *testing.T) {
	oldDoc := `{"status":"sent","createdOn":"AlextDevBot@telegram","attempt":2}`
	var ev NotificationEvent
	if err := json.Unmarshal([]byte(oldDoc), &ev); err != nil {
		t.Fatalf("failed to unmarshal old-shape doc: %v", err)
	}
	if ev.Status != const4notificator.NotificationStatusSent {
		t.Fatalf("legacy Status not read: %q", ev.Status)
	}
	if ev.CreatedOn != "AlextDevBot@telegram" {
		t.Fatalf("legacy CreatedOn not read: %q", ev.CreatedOn)
	}
	if ev.Attempt != 2 {
		t.Fatalf("legacy Attempt not read: %d", ev.Attempt)
	}
	if ev.Deliveries != nil {
		t.Fatalf("expected nil Deliveries for old-shape doc, got %+v", ev.Deliveries)
	}
}

// TestNotificationEvent_Deliveries_RoundTrip proves the new per-channel map
// serializes and deserializes, coexisting with the legacy Status field.
func TestNotificationEvent_Deliveries_RoundTrip(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	ev := NotificationEvent{
		Status:         const4notificator.NotificationStatusSent,
		CreatedAtField: with.CreatedAtField{CreatedAt: now},
		CreatedOn:      "bot@telegram",
		Deliveries: map[const4notificator.ChannelID]*DeliveryAttempt{
			const4notificator.ChannelTelegram: {
				Status:    const4notificator.NotificationStatusError,
				Attempt:   1,
				Permanent: true,
				Error:     &NotificationError{CreatedAtField: with.CreatedAtField{CreatedAt: now}, Type: "blocked", Message: "bot was blocked"},
			},
			const4notificator.ChannelEmail: {
				Status:  const4notificator.NotificationStatusSent,
				Attempt: 1,
				Receipt: "email:42",
			},
		},
	}
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got NotificationEvent
	if err = json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Status != const4notificator.NotificationStatusSent {
		t.Fatalf("legacy status lost: %q", got.Status)
	}
	tg := got.Deliveries[const4notificator.ChannelTelegram]
	if tg == nil || !tg.Permanent || tg.Status != const4notificator.NotificationStatusError || tg.Error == nil {
		t.Fatalf("telegram delivery not round-tripped: %+v", tg)
	}
	em := got.Deliveries[const4notificator.ChannelEmail]
	if em == nil || em.Receipt != "email:42" || em.Status != const4notificator.NotificationStatusSent {
		t.Fatalf("email delivery not round-tripped: %+v", em)
	}
}
