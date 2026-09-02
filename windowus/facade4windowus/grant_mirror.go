package facade4windowus

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

// ErrGrantMirrorAccessDenied is the single uniform refusal of the family-side
// control. As on the authority port, "no such grant" and "not your grant" must
// answer identically, or the mirror collection becomes an oracle over other
// families' window ids.
var ErrGrantMirrorAccessDenied = fmt.Errorf("%w: window grant access denied", facade.ErrForbidden)

// GrantMirrorContent is everything the mirror needs that the window record
// itself does not carry: the two display strings the family app renders without
// a cross-space read it is not authorised to make.
type GrantMirrorContent struct {
	// Window is the AUTHORITATIVE record the mirror is derived from.
	Window *dbo4windowus.WindowDbo

	// HostSpaceTitle is the host Space's display title.
	HostSpaceTitle string

	// SubjectTitle is the subject's display name.
	SubjectTitle string

	// Now is the write clock.
	Now time.Time
}

// GrantMirrorSync is a mirror write that has already read what it is about to
// overwrite.
//
// It exists as a type rather than as a single function because the mirror
// carries ONE field the family side owns -- Suppressed -- and a blind upsert
// would silently un-suppress a projection the holder had stopped. Making the
// read a precondition of the write means a caller cannot forget it: the zero
// value refuses to save.
//
// The split also serves the transaction rule. sneatcoretesting.NewMemoryDB
// mirrors Firestore, which forbids a read after the first write in a
// transaction, so LoadGrantMirrorTx belongs with the caller's other reads and
// SaveTx with the caller's writes.
type GrantMirrorSync struct {
	loaded      bool
	homeSpaceID coretypes.SpaceID
	windowID    string
	entry       dal4windowus.GrantMirrorEntry
	existed     bool
}

// LoadGrantMirrorTx reads the current mirror, if there is one. Call it with the
// caller's other reads, BEFORE the transaction's first write.
func LoadGrantMirrorTx(
	ctx context.Context,
	tx dal.ReadSession,
	homeSpaceID coretypes.SpaceID,
	windowID string,
) (GrantMirrorSync, error) {
	if tx == nil {
		return GrantMirrorSync{}, fmt.Errorf("grant mirror read session is nil")
	}
	entry, err := dal4windowus.NewGrantMirrorEntry(homeSpaceID, windowID, nil)
	if err != nil {
		return GrantMirrorSync{}, err
	}
	sync := GrantMirrorSync{loaded: true, homeSpaceID: homeSpaceID, windowID: windowID, entry: entry}
	if err = tx.Get(ctx, entry.Record); err != nil {
		if dalrecord.IsNotFound(err) {
			return sync, nil
		}
		return GrantMirrorSync{}, fmt.Errorf("failed to read window grant mirror: %w", err)
	}
	sync.existed = true
	return sync, nil
}

// SaveTx rebuilds the mirror from the authoritative record, preserving the
// family-owned Suppressed flag read by LoadGrantMirrorTx.
func (v GrantMirrorSync) SaveTx(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	content GrantMirrorContent,
) error {
	if !v.loaded {
		return fmt.Errorf(
			"window grant mirror must be read with LoadGrantMirrorTx before it is written, or the family-owned 'suppressed' flag is silently blanked")
	}
	if tx == nil {
		return fmt.Errorf("grant mirror transaction is nil")
	}
	if content.Window == nil {
		return validation.NewErrRequestIsMissingRequiredField("window")
	}
	if err := content.Window.Validate(); err != nil {
		return fmt.Errorf("refusing to mirror an invalid window record: %w", err)
	}
	// The mirror belongs in the window's OWN home Space. Writing it anywhere
	// else would put a family's grant in a stranger's Space.
	if content.Window.HomeSpaceID != v.homeSpaceID {
		return validation.NewErrBadRequestFieldValue("homeSpaceID",
			fmt.Sprintf("window's home space is %q, mirror was loaded for %q", content.Window.HomeSpaceID, v.homeSpaceID))
	}
	if strings.TrimSpace(content.HostSpaceTitle) == "" {
		return validation.NewErrRequestIsMissingRequiredField("hostSpaceTitle")
	}
	if strings.TrimSpace(content.SubjectTitle) == "" {
		return validation.NewErrRequestIsMissingRequiredField("subjectTitle")
	}
	if content.Now.IsZero() {
		return validation.NewErrRequestIsMissingRequiredField("now")
	}

	suppressed := false
	if v.existed && v.entry.Data != nil {
		suppressed = v.entry.Data.Suppressed
	}

	dbo := &dbo4windowus.WindowGrantMirrorDbo{
		WindowID:       v.windowID,
		HostSpaceID:    content.Window.HostSpaceID,
		HostSpaceTitle: strings.TrimSpace(content.HostSpaceTitle),
		SubjectTitle:   strings.TrimSpace(content.SubjectTitle),
		Relation:       content.Window.Relation,
		Scope:          append(make([]dbo4windowus.WindowScope, 0, len(content.Window.Scope)), content.Window.Scope...),
		Status:         content.Window.Status,
		HolderUserID:   content.Window.HolderUserID,
		Suppressed:     suppressed,
		UpdatedAt:      content.Now.UTC(),
	}
	if err := dbo.Validate(); err != nil {
		return fmt.Errorf("invalid window grant mirror: %w", err)
	}
	entry, err := dal4windowus.NewGrantMirrorEntry(v.homeSpaceID, v.windowID, dbo)
	if err != nil {
		return err
	}
	return tx.Set(ctx, entry.Record)
}

// SetGrantSuppressed is the family side's STOP THE PROJECTION control, and the
// only write a family-side actor ever makes about a window.
//
// It writes into the HOME Space only. No family-side actor ever writes into the
// host Space -- that is what keeps the closed set of privileged cross-space
// writers unamended -- and suppressing is not ending the grant: ending it is
// always a host-side act.
//
// Only the window's HOLDER may call it. Not "anyone in the family Space": a
// home Space may hold an ex-partner or a lodger, who can already see the
// projected schedule and must not be able to cut the holder off from it.
func SetGrantSuppressed(
	ctx facade.ContextWithUser,
	homeSpaceID coretypes.SpaceID,
	windowID string,
	suppressed bool,
) error {
	if ctx.User() == nil || ctx.User().GetUserID() == "" {
		return fmt.Errorf("%w: suppressing a window grant requires an actor", facade.ErrUnauthorized)
	}
	callerUserID := ctx.User().GetUserID()

	// Validate the address before any key builder can panic on it.
	if _, err := dal4windowus.NewGrantMirrorKey(homeSpaceID, windowID); err != nil {
		return err
	}

	return facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		sync, err := LoadGrantMirrorTx(txCtx, tx, homeSpaceID, windowID)
		if err != nil {
			return err
		}
		// A missing mirror and somebody else's mirror answer identically.
		if !sync.existed || sync.entry.Data == nil || sync.entry.Data.HolderUserID != callerUserID {
			return ErrGrantMirrorAccessDenied
		}
		if sync.entry.Data.Suppressed == suppressed {
			return nil
		}
		return tx.Update(txCtx, sync.entry.Key, []update.Update{
			update.ByFieldName("suppressed", suppressed),
			update.ByFieldName("updatedAt", time.Now().UTC()),
		})
	})
}
