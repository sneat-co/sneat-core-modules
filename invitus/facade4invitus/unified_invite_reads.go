package facade4invitus

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// MaxInviteResponsesPerTarget bounds the MVP host query. Callers can surface
// Truncated and use aggregate counters when a target grows beyond this limit.
const MaxInviteResponsesPerTarget = 500

// InviteResponseRecord keeps the first-class response identity alongside its
// persisted value.
type InviteResponseRecord struct {
	ResponseID string
	Response   dbo4invitus.InviteResponseDbo
}

// InviteResponseSummary is the host-facing projection. Sensitive response
// details (dietary notes, comments, self-identified names, operation IDs) stay
// available only to the responder through GetMyInviteResponse.
type InviteResponseSummary struct {
	InviteID        string
	Target          dbo4invitus.Target
	ResponderUserID string
	Status          dbo4invitus.ResponseStatus
	SubmittedAt     time.Time
	UpdatedAt       time.Time
}

type InviteResponseSummaryRecord struct {
	ResponseID string
	Response   InviteResponseSummary
}

type ListInviteResponsesResult struct {
	Responses []InviteResponseSummaryRecord
	Truncated bool
}

// ResolveInvite returns an invitation only after applying actor and lifecycle
// policy. Open invites are available to any authenticated actor; targeted
// invites are available only to their intended recipient.
func (s *Service) ResolveInvite(
	ctx facade.ContextWithUser,
	inviteID string,
) (result dbo4invitus.InviteDbo, err error) {
	actorUserID, err := authenticatedUserID(ctx)
	if err != nil {
		return result, err
	}
	if inviteID == "" {
		return result, fmt.Errorf("inviteID is required")
	}
	err = s.db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		invite, loadErr := getUnifiedInvite(txCtx, tx, inviteID)
		if loadErr != nil {
			return loadErr
		}
		if authErr := authorizeInviteResponse(actorUserID, invite, s.now().UTC()); authErr != nil {
			return authErr
		}
		result = *invite
		return nil
	})
	return result, err
}

// GetMyInviteResponse returns only the authenticated user's response. For a
// targeted invite, the actor must also be its intended recipient.
func (s *Service) GetMyInviteResponse(
	ctx facade.ContextWithUser,
	inviteID string,
) (result InviteResponseRecord, err error) {
	actorUserID, err := authenticatedUserID(ctx)
	if err != nil {
		return result, err
	}
	if inviteID == "" {
		return result, fmt.Errorf("inviteID is required")
	}

	err = s.db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		invite, loadErr := getUnifiedInvite(txCtx, tx, inviteID)
		if loadErr != nil {
			return loadErr
		}
		if invite.Kind == dbo4invitus.InviteKindTargeted && invite.ToUserID != actorUserID {
			return ErrForbidden
		}
		responseID := inviteResponseID(inviteID, actorUserID)
		response, found, responseErr := getInviteResponse(txCtx, tx, responseID)
		if responseErr != nil {
			return responseErr
		}
		if !found {
			return fmt.Errorf("%w: %s", ErrInviteResponseNotFound, responseID)
		}
		if validateErr := response.Validate(); validateErr != nil {
			return fmt.Errorf("invite response %q is invalid: %w", responseID, validateErr)
		}
		if response.InviteID != inviteID || response.ResponderUserID != actorUserID {
			return fmt.Errorf("invite response %q identity does not match lookup", responseID)
		}
		if response.TargetKey != invite.Target.IndexKey() {
			return fmt.Errorf("invite response %q target does not match invite", responseID)
		}
		result = InviteResponseRecord{ResponseID: responseID, Response: *response}
		return nil
	})
	return result, err
}

// ListInviteResponsesByTarget lists response records for a space-bound target.
// The actor must be a current member of that target's space. Non-space targets
// fail closed until their owning domain supplies an explicit authorization
// boundary.
func (s *Service) ListInviteResponsesByTarget(
	ctx facade.ContextWithUser,
	target dbo4invitus.Target,
) (result ListInviteResponsesResult, err error) {
	actorUserID, err := authenticatedUserID(ctx)
	if err != nil {
		return result, err
	}
	if err = target.Validate(); err != nil {
		return result, fmt.Errorf("invalid invite response target: %w", err)
	}
	if target.SpaceID() == "" {
		return result, ErrForbidden
	}
	targetKey := target.IndexKey()

	err = s.db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		if authErr := s.authorizeSpaceMemberForTarget(txCtx, tx, actorUserID, target); authErr != nil {
			return authErr
		}
		query := dal.From(dal.NewCollectionRef(inviteResponsesCollection, "", invitusSystemKey())).
			NewQuery().
			WhereField("targetKey", dal.Equal, targetKey).
			Limit(MaxInviteResponsesPerTarget + 1).
			SelectIntoRecord(func() record.Record {
				return record.NewRecordWithIncompleteKey(
					inviteResponsesCollection,
					reflect.String,
					new(dbo4invitus.InviteResponseDbo),
				)
			})
		records, queryErr := dal.ExecuteQueryAndReadAllToRecords(txCtx, query, tx)
		if queryErr != nil {
			return fmt.Errorf("list invite responses by target: %w", queryErr)
		}
		result.Responses = make([]InviteResponseSummaryRecord, 0, min(len(records), MaxInviteResponsesPerTarget))
		for index, responseRecord := range records {
			if index == MaxInviteResponsesPerTarget {
				result.Truncated = true
				break
			}
			responseID, ok := responseRecord.Key().ID.(string)
			if !ok || responseID == "" {
				return fmt.Errorf("invite response query returned a record without a string ID")
			}
			response, ok := responseRecord.Data().(*dbo4invitus.InviteResponseDbo)
			if !ok || response == nil {
				return fmt.Errorf("invite response %q has unexpected record data", responseID)
			}
			if validateErr := response.Validate(); validateErr != nil {
				return fmt.Errorf("invite response %q is invalid: %w", responseID, validateErr)
			}
			if response.TargetKey != targetKey {
				return fmt.Errorf("invite response %q does not match requested target", responseID)
			}
			result.Responses = append(result.Responses, InviteResponseSummaryRecord{
				ResponseID: responseID,
				Response: InviteResponseSummary{
					InviteID:        response.InviteID,
					Target:          response.Target,
					ResponderUserID: response.ResponderUserID,
					Status:          response.Status,
					SubmittedAt:     response.SubmittedAt,
					UpdatedAt:       response.UpdatedAt,
				},
			})
		}
		sort.Slice(result.Responses, func(i, j int) bool {
			return result.Responses[i].ResponseID < result.Responses[j].ResponseID
		})
		return nil
	})
	return result, err
}
