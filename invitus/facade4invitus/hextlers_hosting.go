package facade4invitus

import (
	"context"
	"encoding/base64"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// HextlersHostingInvites implements Invitus's private TEST product contract.
// The product supplies its own authorized DALgo transaction for issue/read.
type HextlersHostingInvites struct{}

var _ contract4invitus.HextlersHostingInvites = HextlersHostingInvites{}

func hasPrivateHostingInvitePrefix(code string) bool {
	return strings.HasPrefix(strings.TrimSpace(code), contract4invitus.HextlersHostingInviteCodePrefix)
}

func validHextlersHostingInviteCode(code string) bool {
	encoded, ok := strings.CutPrefix(code, contract4invitus.HextlersHostingInviteCodePrefix)
	if !ok || len(encoded) != 32 {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	return err == nil && len(decoded) == 24 && base64.RawURLEncoding.EncodeToString(decoded) == encoded
}

// A private ID or either record marker excludes the invite from generic
// access even if another field has been corrupted or is missing.
func isPrivateHostingInvite(code string, invite *dbo4invitus.InviteDbo) bool {
	return hasPrivateHostingInvitePrefix(code) || invite != nil &&
		(invite.TargetType == dbo4invitus.TargetTypeHextlersHostDays || invite.Environment != "" || invite.HostClaim != nil)
}

// Issue implements the in-process contract. It validates the exact stored
// envelope and compares only immutable inputs when an earlier issue exists.
// specscore:implements https://specscore.org/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate#req:hextlers-private-hosting-invite
func (HextlersHostingInvites) Issue(ctx context.Context, tx dal.ReadwriteTransaction, req contract4invitus.HextlersHostingInviteIssue) (contract4invitus.HextlersHostingInvite, error) {
	if !validHextlersHostingInviteCode(req.Code) {
		return contract4invitus.HextlersHostingInvite{}, contract4invitus.ErrBadHextlersHostingInvite
	}
	addressBinding, err := contract4invitus.NormalizeHextlersHostingInviteAddress(req.Address)
	if err != nil {
		return contract4invitus.HextlersHostingInvite{}, err
	}
	req.Address = strings.TrimSpace(req.Address)
	req.CreatedAt, req.Expires = req.CreatedAt.UTC(), req.Expires.UTC()
	entry := NewMassInviteEntryWithDbo(req.Code, &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypeMass,
			Channel: "email",
			From:    dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: req.FromUserID}},
		},
		TargetType:  dbo4invitus.TargetTypeHextlersHostDays,
		Environment: contract4invitus.HextlersHostingInviteEnvironment,
		Status:      dbo4invitus.InviteStatusPending,
		Address:     req.Address, FromUserID: req.FromUserID,
		GrantUnits: req.Days, Limit: 1,
		CreatedAt: req.CreatedAt, Expires: req.Expires,
	})
	if err := entry.Data.Validate(); err != nil {
		return contract4invitus.HextlersHostingInvite{}, err
	}
	existing := NewMassInviteEntry(req.Code)
	if err := tx.Get(ctx, existing.Record); err == nil {
		receipt, err := hextlersHostingInviteReceipt(existing)
		if err != nil || !sameHextlersHostingInviteBinding(receipt.HextlersHostingInviteIssue, req, addressBinding) {
			return contract4invitus.HextlersHostingInvite{}, contract4invitus.ErrHextlersHostingInviteConflict
		}
		return receipt, nil
	} else if !record.IsNotFound(err) {
		return contract4invitus.HextlersHostingInvite{}, hextlersInviteStorageError{err}
	}
	if err := tx.Insert(ctx, entry.Record); err != nil {
		return contract4invitus.HextlersHostingInvite{}, hextlersInviteStorageError{err}
	}
	return contract4invitus.HextlersHostingInvite{HextlersHostingInviteIssue: req}, nil
}

// Both addresses have already passed record validation. Compare their lookup
// form while preserving the original bare address on any retry receipt.
func sameHextlersHostingInviteBinding(existing, requested contract4invitus.HextlersHostingInviteIssue, requestedAddress string) bool {
	existingAddress, err := contract4invitus.NormalizeHextlersHostingInviteAddress(existing.Address)
	return err == nil && existingAddress == requestedAddress &&
		existing.FromUserID == requested.FromUserID && existing.Days == requested.Days &&
		existing.Expires.Equal(requested.Expires) && existing.CreatedAt.Equal(requested.CreatedAt)
}

func (HextlersHostingInvites) Read(ctx context.Context, getter dal.ReadSession, code string) (contract4invitus.HextlersHostingInvite, error) {
	if !validHextlersHostingInviteCode(code) {
		return contract4invitus.HextlersHostingInvite{}, record.ErrRecordNotFound
	}
	entry := NewMassInviteEntry(code)
	if err := getter.Get(ctx, entry.Record); err != nil {
		if record.IsNotFound(err) {
			return contract4invitus.HextlersHostingInvite{}, record.ErrRecordNotFound
		}
		return contract4invitus.HextlersHostingInvite{}, hextlersInviteStorageError{err}
	}
	return hextlersHostingInviteReceipt(entry)
}

func hextlersHostingInviteReceipt(entry InviteEntry) (contract4invitus.HextlersHostingInvite, error) {
	invite := entry.Data
	if !validHextlersInviteEntry(entry) {
		return contract4invitus.HextlersHostingInvite{}, record.ErrRecordNotFound
	}
	return contract4invitus.HextlersHostingInvite{
		HextlersHostingInviteIssue: hextlersInviteIssue(entry),
		Sent:                       invite.Sent, Claimed: invite.Claimed, Revoked: invite.Revoked, ToUserID: invite.ToUserID,
	}, nil
}

func hextlersInviteIssue(entry InviteEntry) contract4invitus.HextlersHostingInviteIssue {
	invite := entry.Data
	return contract4invitus.HextlersHostingInviteIssue{
		Code: entry.ID, FromUserID: invite.FromUserID, Address: invite.Address,
		Days: invite.GrantUnits, CreatedAt: invite.CreatedAt, Expires: invite.Expires,
	}
}

// Storage errors can contain document paths. Preserve their identity for the
// caller's transaction handling without printing the secret code in Error.
type hextlersInviteStorageError struct{ cause error }

func (hextlersInviteStorageError) Error() string   { return "Hextlers hosting invitation storage failed" }
func (e hextlersInviteStorageError) Unwrap() error { return e.cause }
