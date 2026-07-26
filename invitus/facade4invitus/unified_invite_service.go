package facade4invitus

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

const (
	systemExtensionsCollection = "ext"
	invitusSystemID            = "invitus"
	inviteResponsesCollection  = "inviteResponses"
	inviteOperationsCollection = "operations"
)

var (
	ErrUnauthenticated         = errors.New("authenticated user is required")
	ErrForbidden               = errors.New("invite operation is forbidden")
	ErrInviteNotFound          = errors.New("invite not found")
	ErrInviteResponseNotFound  = errors.New("invite response not found")
	ErrInviteClosed            = errors.New("invite is closed")
	ErrInviteLimitReached      = errors.New("invite response limit reached")
	ErrIdempotencyConflict     = errors.New("idempotency operation was reused with a different request")
	ErrMembershipNotWired      = errors.New("space membership authorizer is not configured")
	ErrTargetLifecycleNotWired = errors.New("target lifecycle authorizer is not configured")
)

// SpaceMembershipAuthorizer is the small host boundary needed by Invitus.
// Passing the transaction read session keeps authorization and invite creation
// in one consistent transaction.
type SpaceMembershipAuthorizer interface {
	IsSpaceMember(ctx context.Context, reader dal.ReadSession, spaceID, userID string) (bool, error)
}

type SpaceMembershipAuthorizerFunc func(
	ctx context.Context,
	reader dal.ReadSession,
	spaceID, userID string,
) (bool, error)

func (f SpaceMembershipAuthorizerFunc) IsSpaceMember(
	ctx context.Context,
	reader dal.ReadSession,
	spaceID, userID string,
) (bool, error) {
	return f(ctx, reader, spaceID, userID)
}

// TargetLifecycleAuthorizer verifies that a target still accepts invitations
// and responses. The reader is the Invitus mutation transaction, allowing the
// target owner to serialize lifecycle changes with the pending write.
type TargetLifecycleAuthorizer interface {
	AuthorizeActiveInviteTarget(
		ctx context.Context,
		reader dal.ReadSession,
		target dbo4invitus.Target,
	) error
}

type TargetLifecycleAuthorizerFunc func(
	ctx context.Context,
	reader dal.ReadSession,
	target dbo4invitus.Target,
) error

func (f TargetLifecycleAuthorizerFunc) AuthorizeActiveInviteTarget(
	ctx context.Context,
	reader dal.ReadSession,
	target dbo4invitus.Target,
) error {
	return f(ctx, reader, target)
}

// CreateInviteCommand creates either a targeted or an open invitation.
// OperationID is stable for the logical action; RequestID identifies its exact
// payload. Reusing an OperationID with a different request fails closed.
type CreateInviteCommand struct {
	OperationID string
	RequestID   string
	Kind        dbo4invitus.InviteKind
	Channel     dbo4invitus.InviteChannel
	Target      dbo4invitus.Target
	ToUserID    string
	Message     string
	Limit       int
	ExpiresAt   *time.Time
	RsvpBy      *time.Time
	Visibility  dbo4invitus.InviteVisibility
}

type CreateInviteResult struct {
	InviteID    string
	OperationID string
	Invite      dbo4invitus.InviteDbo
	Created     bool
}

// SubmitInviteResponseCommand creates or replaces the authenticated user's one
// canonical response to an invite. It never joins a space.
type SubmitInviteResponseCommand struct {
	OperationID string
	RequestID   string
	InviteID    string
	Status      dbo4invitus.ResponseStatus
	Adults      int
	Children    int
	Dietary     string
	Comment     string

	SelfIdentifiedName       string
	SelfIdentifiedFamilyName string
}

type SubmitInviteResponseResult struct {
	ResponseID  string
	OperationID string
	Response    dbo4invitus.InviteResponseDbo
	Created     bool
	Changed     bool
}

type inviteOperationDbo struct {
	Type             string                         `json:"type" firestore:"type"`
	ActorUserID      string                         `json:"actorUserID" firestore:"actorUserID"`
	OperationID      string                         `json:"operationID" firestore:"operationID"`
	RequestID        string                         `json:"requestID" firestore:"requestID"`
	ResourceID       string                         `json:"resourceID" firestore:"resourceID"`
	Fingerprint      string                         `json:"fingerprint" firestore:"fingerprint"`
	CreatedAt        time.Time                      `json:"createdAt" firestore:"createdAt"`
	ResponseSnapshot *dbo4invitus.InviteResponseDbo `json:"responseSnapshot,omitempty" firestore:"responseSnapshot,omitempty"`
}

func invitusSystemKey() *record.Key {
	return record.NewKeyWithID(systemExtensionsCollection, invitusSystemID)
}

// NewUnifiedInviteKey addresses /ext/invitus/invites/{inviteID}. New code
// should use this key; legacy root-level invite keys remain supported.
func NewUnifiedInviteKey(inviteID string) *record.Key {
	return record.NewKeyWithParentAndID(invitusSystemKey(), InvitesCollection, inviteID)
}

// NewInviteResponseKey addresses
// /ext/invitus/inviteResponses/{responseID}.
func NewInviteResponseKey(responseID string) *record.Key {
	return record.NewKeyWithParentAndID(invitusSystemKey(), inviteResponsesCollection, responseID)
}

func newInviteOperationKey(actorUserID, operationID string) *record.Key {
	sum := sha256.Sum256([]byte(actorUserID + "\x00" + operationID))
	return record.NewKeyWithParentAndID(
		invitusSystemKey(),
		inviteOperationsCollection,
		"op_"+hex.EncodeToString(sum[:20]),
	)
}

func newInviteID() (string, error) {
	var value [18]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("generate invite ID: %w", err)
	}
	return "in_" + base64.RawURLEncoding.EncodeToString(value[:]), nil
}

func inviteResponseID(inviteID, responderUserID string) string {
	sum := sha256.Sum256([]byte(inviteID + "\x00" + responderUserID))
	return "ir_" + hex.EncodeToString(sum[:20])
}

func authenticatedUserID(ctx facade.ContextWithUser) (string, error) {
	if ctx == nil || ctx.User() == nil || strings.TrimSpace(ctx.User().GetUserID()) == "" {
		return "", ErrUnauthenticated
	}
	return ctx.User().GetUserID(), nil
}

func validateIdempotency(operationID, requestID string) error {
	if strings.TrimSpace(operationID) == "" {
		return validation.NewErrRequestIsMissingRequiredField("operationID")
	}
	if strings.TrimSpace(requestID) == "" {
		return validation.NewErrRequestIsMissingRequiredField("requestID")
	}
	if len(operationID) > 200 {
		return validation.NewErrBadRequestFieldValue("operationID", "must not exceed 200 characters")
	}
	if len(requestID) > 200 {
		return validation.NewErrBadRequestFieldValue("requestID", "must not exceed 200 characters")
	}
	return nil
}

func (v CreateInviteCommand) normalized() CreateInviteCommand {
	v.OperationID = strings.TrimSpace(v.OperationID)
	v.RequestID = strings.TrimSpace(v.RequestID)
	if v.Visibility == "" {
		v.Visibility = dbo4invitus.InviteVisibilityCountsOnly
	}
	v.Target.IDs = append([]string(nil), v.Target.IDs...)
	v.Message = strings.TrimSpace(v.Message)
	v.ToUserID = strings.TrimSpace(v.ToUserID)
	if v.ExpiresAt != nil {
		expiresAt := v.ExpiresAt.UTC()
		v.ExpiresAt = &expiresAt
	}
	if v.RsvpBy != nil {
		rsvpBy := v.RsvpBy.UTC()
		v.RsvpBy = &rsvpBy
	}
	return v
}

func (v CreateInviteCommand) Validate() error {
	if err := validateIdempotency(v.OperationID, v.RequestID); err != nil {
		return err
	}
	if err := v.Kind.Validate(); err != nil {
		return err
	}
	if err := dbo4invitus.ValidateChannel(v.Channel, true); err != nil {
		return err
	}
	if err := v.Target.Validate(); err != nil {
		return err
	}
	if err := v.Visibility.Validate(); err != nil {
		return err
	}
	switch v.Kind {
	case dbo4invitus.InviteKindTargeted:
		if v.ToUserID == "" {
			return validation.NewErrRequestIsMissingRequiredField("toUserID")
		}
		if v.Limit != 0 {
			return validation.NewErrBadRequestFieldValue("limit", "is only supported for open invites")
		}
	case dbo4invitus.InviteKindOpen:
		if v.ToUserID != "" {
			return validation.NewErrBadRequestFieldValue("toUserID", "must be empty for an open invite")
		}
		if v.Limit < 0 {
			return validation.NewErrBadRequestFieldValue("limit", "must not be negative")
		}
	}
	if len(v.Message) > 2_000 {
		return validation.NewErrBadRequestFieldValue("message", "must not exceed 2000 characters")
	}
	return nil
}

func (v SubmitInviteResponseCommand) normalized() SubmitInviteResponseCommand {
	v.OperationID = strings.TrimSpace(v.OperationID)
	v.RequestID = strings.TrimSpace(v.RequestID)
	v.InviteID = strings.TrimSpace(v.InviteID)
	v.Dietary = strings.TrimSpace(v.Dietary)
	v.Comment = strings.TrimSpace(v.Comment)
	v.SelfIdentifiedName = strings.TrimSpace(v.SelfIdentifiedName)
	v.SelfIdentifiedFamilyName = strings.TrimSpace(v.SelfIdentifiedFamilyName)
	return v
}

func (v SubmitInviteResponseCommand) Validate() error {
	if err := validateIdempotency(v.OperationID, v.RequestID); err != nil {
		return err
	}
	if v.InviteID == "" {
		return validation.NewErrRequestIsMissingRequiredField("inviteID")
	}
	if err := v.Status.Validate(); err != nil {
		return err
	}
	if v.Adults < 0 {
		return validation.NewErrBadRequestFieldValue("adults", "must not be negative")
	}
	if v.Children < 0 {
		return validation.NewErrBadRequestFieldValue("children", "must not be negative")
	}
	if v.Status == dbo4invitus.ResponseStatusNo && (v.Adults != 0 || v.Children != 0) {
		return validation.NewErrBadRequestFieldValue("status", "a no response cannot include headcount")
	}
	if len(v.Dietary) > 1_000 {
		return validation.NewErrBadRequestFieldValue("dietary", "must not exceed 1000 characters")
	}
	if len(v.Comment) > 2_000 {
		return validation.NewErrBadRequestFieldValue("comment", "must not exceed 2000 characters")
	}
	return nil
}

func requestFingerprint(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode idempotent request: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func getOperation(
	ctx context.Context,
	tx dal.ReadSession,
	key *record.Key,
	fingerprint string,
) (*inviteOperationDbo, error) {
	operation := new(inviteOperationDbo)
	rec := record.NewRecordWithData(key, operation)
	if err := tx.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read invite operation: %w", err)
	}
	if !rec.Exists() {
		return nil, nil
	}
	if operation.Fingerprint != fingerprint {
		return nil, ErrIdempotencyConflict
	}
	return operation, nil
}

func getUnifiedInvite(
	ctx context.Context,
	reader dal.ReadSession,
	inviteID string,
) (*dbo4invitus.InviteDbo, error) {
	invite := new(dbo4invitus.InviteDbo)
	rec := record.NewRecordWithData(NewUnifiedInviteKey(inviteID), invite)
	if err := reader.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return nil, ErrInviteNotFound
		}
		return nil, fmt.Errorf("read invite: %w", err)
	}
	if !rec.Exists() {
		return nil, ErrInviteNotFound
	}
	if invite.SchemaVersion != dbo4invitus.UnifiedInviteSchemaVersion {
		return nil, fmt.Errorf("invite %q has unsupported schema version %d", inviteID, invite.SchemaVersion)
	}
	if err := invite.Validate(); err != nil {
		return nil, fmt.Errorf("invite %q is invalid: %w", inviteID, err)
	}
	return invite, nil
}

// getInvite is an internal raw loader used by mutation code and same-package
// storage tests. Delivery/application callers must use ResolveInvite so
// recipient and lifecycle policy cannot be bypassed.
func (s *Service) getInvite(ctx context.Context, inviteID string) (dbo4invitus.InviteDbo, error) {
	if strings.TrimSpace(inviteID) == "" {
		return dbo4invitus.InviteDbo{}, validation.NewErrRequestIsMissingRequiredField("inviteID")
	}
	invite, err := getUnifiedInvite(ctx, s.db, inviteID)
	if err != nil {
		return dbo4invitus.InviteDbo{}, err
	}
	return *invite, nil
}

func (s *Service) getInviteResponse(ctx context.Context, responseID string) (dbo4invitus.InviteResponseDbo, error) {
	if strings.TrimSpace(responseID) == "" {
		return dbo4invitus.InviteResponseDbo{}, validation.NewErrRequestIsMissingRequiredField("responseID")
	}
	response := new(dbo4invitus.InviteResponseDbo)
	rec := record.NewRecordWithData(NewInviteResponseKey(responseID), response)
	if err := s.db.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return dbo4invitus.InviteResponseDbo{}, fmt.Errorf("%w: %s", ErrInviteResponseNotFound, responseID)
		}
		return dbo4invitus.InviteResponseDbo{}, fmt.Errorf("read invite response: %w", err)
	}
	return *response, nil
}

func (s *Service) authorizeSpaceMemberForTarget(
	ctx context.Context,
	reader dal.ReadSession,
	actorUserID string,
	target dbo4invitus.Target,
) error {
	spaceID := target.SpaceID()
	if spaceID == "" {
		return nil
	}
	if s.spaceMembers == nil {
		return ErrMembershipNotWired
	}
	isMember, err := s.spaceMembers.IsSpaceMember(ctx, reader, spaceID, actorUserID)
	if err != nil {
		return fmt.Errorf("authorize invite creator: %w", err)
	}
	if !isMember {
		return ErrForbidden
	}
	return nil
}

func (s *Service) authorizeActiveInviteTarget(
	ctx context.Context,
	reader dal.ReadSession,
	target dbo4invitus.Target,
) error {
	if target.Type != dbo4invitus.TargetTypeHappening {
		return nil
	}
	if s.targetLifecycle == nil {
		return ErrTargetLifecycleNotWired
	}
	if err := s.targetLifecycle.AuthorizeActiveInviteTarget(ctx, reader, target); err != nil {
		return fmt.Errorf("authorize active invite target: %w", err)
	}
	return nil
}

// CreateInvite creates an open or targeted invite in
// /ext/invitus/invites/{inviteID}.
func (s *Service) CreateInvite(
	ctx facade.ContextWithUser,
	command CreateInviteCommand,
) (result CreateInviteResult, err error) {
	actorUserID, err := authenticatedUserID(ctx)
	if err != nil {
		return result, err
	}
	command = command.normalized()
	if err = command.Validate(); err != nil {
		return result, fmt.Errorf("invalid create invite command: %w", err)
	}
	fingerprint, err := requestFingerprint(command)
	if err != nil {
		return result, err
	}
	operationKey := newInviteOperationKey(actorUserID, command.OperationID)

	err = s.db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		if authErr := s.authorizeSpaceMemberForTarget(txCtx, tx, actorUserID, command.Target); authErr != nil {
			return authErr
		}
		if authErr := s.authorizeActiveInviteTarget(txCtx, tx, command.Target); authErr != nil {
			return authErr
		}
		if operation, getErr := getOperation(txCtx, tx, operationKey, fingerprint); getErr != nil {
			return getErr
		} else if operation != nil {
			invite, loadErr := getUnifiedInvite(txCtx, tx, operation.ResourceID)
			if loadErr != nil {
				return fmt.Errorf("idempotency operation references missing invite %q: %w", operation.ResourceID, loadErr)
			}
			result = CreateInviteResult{
				InviteID:    operation.ResourceID,
				OperationID: command.OperationID,
				Invite:      *invite,
				Created:     false,
			}
			return nil
		}

		inviteID, generateErr := s.newInviteID()
		if generateErr != nil {
			return generateErr
		}
		if strings.TrimSpace(inviteID) == "" {
			return errors.New("invite ID generator returned an empty ID")
		}
		now := s.now().UTC()
		inviteType := dbo4invitus.InviteTypeMass
		var to *dbo4invitus.InviteTo
		if command.Kind == dbo4invitus.InviteKindTargeted {
			inviteType = dbo4invitus.InviteTypePersonal
			to = &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
				Channel: command.Channel,
				UserID:  command.ToUserID,
			}}
		}
		target := command.Target
		invite := dbo4invitus.InviteDbo{
			SchemaVersion: dbo4invitus.UnifiedInviteSchemaVersion,
			Kind:          command.Kind,
			Target:        &target,
			Visibility:    command.Visibility,
			RsvpBy:        command.RsvpBy,
			OperationID:   command.OperationID,
			RequestID:     command.RequestID,
			InviteBase: dbo4invitus.InviteBase{
				Type:    inviteType,
				Channel: command.Channel,
				From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{
					Channel: command.Channel,
					UserID:  actorUserID,
				}},
				To: to,
			},
			Status:     dbo4invitus.InviteStatusPending,
			CreatedAt:  now,
			FromUserID: actorUserID,
			ToUserID:   command.ToUserID,
			Message:    command.Message,
			Limit:      command.Limit,
		}
		if command.ExpiresAt != nil {
			invite.Expires = command.ExpiresAt.UTC()
		}
		if validateErr := invite.Validate(); validateErr != nil {
			return fmt.Errorf("invalid invite record: %w", validateErr)
		}
		if insertErr := tx.Insert(txCtx, record.NewRecordWithData(NewUnifiedInviteKey(inviteID), &invite)); insertErr != nil {
			return fmt.Errorf("insert invite: %w", insertErr)
		}
		operation := inviteOperationDbo{
			Type:        "create-invite",
			ActorUserID: actorUserID,
			OperationID: command.OperationID,
			RequestID:   command.RequestID,
			ResourceID:  inviteID,
			Fingerprint: fingerprint,
			CreatedAt:   now,
		}
		if insertErr := tx.Insert(txCtx, record.NewRecordWithData(operationKey, &operation)); insertErr != nil {
			return fmt.Errorf("insert invite operation: %w", insertErr)
		}
		result = CreateInviteResult{
			InviteID:    inviteID,
			OperationID: command.OperationID,
			Invite:      invite,
			Created:     true,
		}
		return nil
	})
	return result, err
}

func authorizeInviteResponse(actorUserID string, invite *dbo4invitus.InviteDbo, now time.Time) error {
	switch invite.Status {
	case dbo4invitus.InviteStatusRevoked, dbo4invitus.InviteStatusExpired:
		return ErrInviteClosed
	}
	if !invite.Expires.IsZero() && !now.Before(invite.Expires) {
		return ErrInviteClosed
	}
	if invite.RsvpBy != nil && !now.Before(*invite.RsvpBy) {
		return ErrInviteClosed
	}
	if invite.Kind == dbo4invitus.InviteKindTargeted && invite.ToUserID != actorUserID {
		return ErrForbidden
	}
	return nil
}

func getInviteResponse(
	ctx context.Context,
	reader dal.ReadSession,
	responseID string,
) (*dbo4invitus.InviteResponseDbo, bool, error) {
	response := new(dbo4invitus.InviteResponseDbo)
	rec := record.NewRecordWithData(NewInviteResponseKey(responseID), response)
	if err := reader.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read invite response: %w", err)
	}
	if !rec.Exists() {
		return nil, false, nil
	}
	return response, true, nil
}

func responseSemanticallyEqual(a, b dbo4invitus.InviteResponseDbo) bool {
	return a.Status == b.Status &&
		a.Adults == b.Adults &&
		a.Children == b.Children &&
		a.Dietary == b.Dietary &&
		a.Comment == b.Comment &&
		a.SelfIdentifiedName == b.SelfIdentifiedName &&
		a.SelfIdentifiedFamilyName == b.SelfIdentifiedFamilyName
}

func removeResponseContribution(invite *dbo4invitus.InviteDbo, response dbo4invitus.InviteResponseDbo) {
	switch response.Status {
	case dbo4invitus.ResponseStatusYes:
		invite.Going--
		invite.Adults -= response.Adults
		invite.Children -= response.Children
	case dbo4invitus.ResponseStatusMaybe:
		invite.Maybe--
	case dbo4invitus.ResponseStatusNo:
		invite.Declined--
	}
}

func addResponseContribution(invite *dbo4invitus.InviteDbo, response dbo4invitus.InviteResponseDbo) {
	switch response.Status {
	case dbo4invitus.ResponseStatusYes:
		invite.Going++
		invite.Adults += response.Adults
		invite.Children += response.Children
	case dbo4invitus.ResponseStatusMaybe:
		invite.Maybe++
	case dbo4invitus.ResponseStatusNo:
		invite.Declined++
	}
}

// SubmitInviteResponse transactionally updates the response and invite social
// proof. It is deliberately attendance-only and never invokes JoinSpace.
func (s *Service) SubmitInviteResponse(
	ctx facade.ContextWithUser,
	command SubmitInviteResponseCommand,
) (result SubmitInviteResponseResult, err error) {
	actorUserID, err := authenticatedUserID(ctx)
	if err != nil {
		return result, err
	}
	command = command.normalized()
	if err = command.Validate(); err != nil {
		return result, fmt.Errorf("invalid submit invite response command: %w", err)
	}
	fingerprint, err := requestFingerprint(command)
	if err != nil {
		return result, err
	}
	operationKey := newInviteOperationKey(actorUserID, command.OperationID)
	responseID := inviteResponseID(command.InviteID, actorUserID)

	err = s.db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		loadedInvite, loadErr := getUnifiedInvite(txCtx, tx, command.InviteID)
		if loadErr != nil {
			return loadErr
		}
		// Work on a value copy. Besides making the aggregate boundary explicit,
		// this prevents in-memory adapters that return pointer-backed records from
		// observing counter mutations before tx.Set succeeds.
		inviteValue := *loadedInvite
		invite := &inviteValue
		now := s.now().UTC()
		if authErr := authorizeInviteResponse(actorUserID, invite, now); authErr != nil {
			return authErr
		}
		if authErr := s.authorizeActiveInviteTarget(txCtx, tx, *invite.Target); authErr != nil {
			return authErr
		}
		if operation, getErr := getOperation(txCtx, tx, operationKey, fingerprint); getErr != nil {
			return getErr
		} else if operation != nil {
			response := operation.ResponseSnapshot
			if response == nil {
				// Compatibility with operation markers written before response
				// snapshots were added. New markers always take the branch
				// above so a replay remains stable after later response changes.
				var found bool
				var responseErr error
				response, found, responseErr = getInviteResponse(txCtx, tx, operation.ResourceID)
				if responseErr != nil {
					return responseErr
				}
				if !found {
					return fmt.Errorf("idempotency operation references missing invite response %q", operation.ResourceID)
				}
			}
			if validateErr := response.Validate(); validateErr != nil {
				return fmt.Errorf("idempotency operation has invalid invite response snapshot: %w", validateErr)
			}
			if response.InviteID != command.InviteID || response.ResponderUserID != actorUserID {
				return errors.New("idempotency operation has inconsistent invite response identity")
			}
			result = SubmitInviteResponseResult{
				ResponseID:  operation.ResourceID,
				OperationID: command.OperationID,
				Response:    *response,
				Created:     false,
				Changed:     false,
			}
			return nil
		}

		previous, found, responseErr := getInviteResponse(txCtx, tx, responseID)
		if responseErr != nil {
			return responseErr
		}
		if !found && invite.Kind == dbo4invitus.InviteKindOpen &&
			invite.Limit > 0 && invite.ResponseCount >= invite.Limit {
			return ErrInviteLimitReached
		}
		response := dbo4invitus.InviteResponseDbo{
			InviteID:                 command.InviteID,
			Target:                   *invite.Target,
			TargetKey:                invite.Target.IndexKey(),
			ResponderUserID:          actorUserID,
			Status:                   command.Status,
			Adults:                   command.Adults,
			Children:                 command.Children,
			Dietary:                  command.Dietary,
			Comment:                  command.Comment,
			SelfIdentifiedName:       command.SelfIdentifiedName,
			SelfIdentifiedFamilyName: command.SelfIdentifiedFamilyName,
			ViaAccount:               true,
			SubmittedAt:              now,
			UpdatedAt:                now,
			OperationID:              command.OperationID,
			RequestID:                command.RequestID,
		}
		created := !found
		changed := true
		if found {
			response.SubmittedAt = previous.SubmittedAt
			changed = !responseSemanticallyEqual(*previous, response)
		}
		if validateErr := response.Validate(); validateErr != nil {
			return fmt.Errorf("invalid invite response record: %w", validateErr)
		}

		if created {
			invite.ResponseCount++
			addResponseContribution(invite, response)
		} else if changed {
			removeResponseContribution(invite, *previous)
			addResponseContribution(invite, response)
		}
		if validateErr := invite.Validate(); validateErr != nil {
			return fmt.Errorf("invalid invite counters: %w", validateErr)
		}
		if changed || created {
			if setErr := tx.Set(txCtx, record.NewRecordWithData(NewUnifiedInviteKey(command.InviteID), invite)); setErr != nil {
				return fmt.Errorf("update invite counters: %w", setErr)
			}
			responseRecord := record.NewRecordWithData(NewInviteResponseKey(responseID), &response)
			if created {
				if insertErr := tx.Insert(txCtx, responseRecord); insertErr != nil {
					return fmt.Errorf("insert invite response: %w", insertErr)
				}
			} else if setErr := tx.Set(txCtx, responseRecord); setErr != nil {
				return fmt.Errorf("replace invite response: %w", setErr)
			}
		} else {
			response = *previous
		}
		operation := inviteOperationDbo{
			Type:             "submit-invite-response",
			ActorUserID:      actorUserID,
			OperationID:      command.OperationID,
			RequestID:        command.RequestID,
			ResourceID:       responseID,
			Fingerprint:      fingerprint,
			CreatedAt:        now,
			ResponseSnapshot: &response,
		}
		if insertErr := tx.Insert(txCtx, record.NewRecordWithData(operationKey, &operation)); insertErr != nil {
			return fmt.Errorf("insert invite response operation: %w", insertErr)
		}
		result = SubmitInviteResponseResult{
			ResponseID:  responseID,
			OperationID: command.OperationID,
			Response:    response,
			Created:     created,
			Changed:     changed,
		}
		return nil
	})
	return result, err
}
