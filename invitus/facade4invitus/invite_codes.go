package facade4invitus

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

// InviteCodes are the codes that the invites of one person to one thing can
// have. They are derived, so nobody stores them. An invite is stored in the form
// of the time when it was made, a long ID or a short code. So both forms are
// looked up before an invite is made or ended, and there is never a second one,
// whatever the rule says now and said before.
type InviteCodes struct {
	Rule dbo4invitus.CodeRule
	// Of returns code number n of a length, or "" when there is none. Number 0 is
	// used, unless another invite already has it, see also Renew.
	Of func(length, n int) string
	// Max is how many numbers there are.
	Max int
	// Renew means that an invite that was ended or has expired is followed by a new
	// one with the next number. Without Renew it stays the only one.
	Renew bool
}

// walk shows the stored invites with the same person and targets as like, until
// visit returns true. Then free is the code for a new one after all of them, or "".
// It runs in the transaction that inserts the new one, so two servers that go by
// different rules do not both make one.
func (c InviteCodes) walk(ctx context.Context, getter dal.ReadSession, like dbo4invitus.InviteDbo, visit func(InviteEntry) bool) (free string, err error) {
	for n := range c.Max {
		unused := true
		for i, length := range []int{c.Rule.Length, c.Rule.Other} {
			id := ""
			if length != 0 {
				id = c.Of(length, n)
			}
			if id == "" {
				continue
			}
			invite := NewMassInviteEntry(id)
			if err = getter.Get(ctx, invite.Record); record.IsNotFound(err) {
				if i == 0 && free == "" {
					free = id
				}
				continue
			} else if err != nil {
				return "", fmt.Errorf("failed to read an invite: %w", HideCode(err, id))
			}
			unused = false
			if !sameInvitation(*invite.Data, like) {
				continue // the code belongs to somebody else
			}
			free = ""
			if visit(invite) {
				return "", nil
			}
		}
		if unused {
			break
		}
	}
	return free, nil
}

// Find returns all stored invites with the same type, person and targets as like.
func (c InviteCodes) Find(ctx context.Context, getter dal.ReadSession, like dbo4invitus.InviteDbo) (invites []InviteEntry, err error) {
	_, err = c.walk(ctx, getter, like, func(invite InviteEntry) bool {
		invites = append(invites, invite)
		return false
	})
	return invites, err
}

func (c InviteCodes) write(ctx context.Context, tx dal.ReadwriteTransaction, request CreateMassInviteRequest) (response CreateInviteResponse, err error) {
	free, err := c.walk(ctx, tx, request.Invite, func(invite InviteEntry) bool {
		if c.Renew && InviteEnded(*invite.Data, time.Now()) {
			return false
		}
		response.Invite = invite
		return true
	})
	if err != nil {
		return response, err
	}
	if response.Invite.Data != nil {
		if !sameBinding(*response.Invite.Data, request.Invite) {
			return response, ErrReservedInviteConflict
		}
		return response, nil
	}
	if !dbo4invitus.IsMassInviteCode(free) {
		return response, ErrInviteCodeTaken
	}
	invite := NewMassInviteEntryWithDbo(free, &request.Invite)
	if err = tx.Insert(ctx, invite.Record); err == nil {
		response.Invite = invite
	}
	return response, HideCode(err, free)
}

// CreateMassInviteOnce makes an invite with the first free code, or returns the
// one that exists, in any of its forms and, without Renew, in any state. With
// ErrReservedInviteConflict it also returns the invite that has other terms. It
// works in process only.
func CreateMassInviteOnce(ctx facade.ContextWithUser, codes InviteCodes, request CreateMassInviteRequest, remote func() dbmodels.RemoteClientInfo) (response CreateInviteResponse, err error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return response, err
	}
	if err = validReservation(request); err != nil {
		return response, err
	}
	if codes.Rule.PIN == dbo4invitus.PINRequired && request.Invite.Pin == "" {
		return response, fmt.Errorf("invalid request: %w", validation.NewErrRecordIsMissingRequiredField("invite.pin"))
	}
	return service.createMassInvite(ctx, request, remote, codes.write)
}

// InviteEnded reports whether nobody can use the invite any more because it was
// revoked or is past its time.
func InviteEnded(invite dbo4invitus.InviteDbo, now time.Time) bool {
	return invite.Status == dbo4invitus.InviteStatusRevoked || invite.Status == dbo4invitus.InviteStatusExpired ||
		!invite.Expires.IsZero() && !now.Before(invite.Expires)
}

// sameInvitation reports whether both are an invite of one person to one thing.
func sameInvitation(a, b dbo4invitus.InviteDbo) bool {
	return a.Type == b.Type && a.TargetType == b.TargetType && a.FromUserID == b.FromUserID && slices.Equal(a.TargetIDs, b.TargetIDs)
}
