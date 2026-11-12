// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// SystemChildReceipt is a durable native receipt persisted atomically with
// system-created Spaces. It preserves replay validation and crash recovery
// without writing a space brief or spaceIDs into the creator's user record.
type SystemChildReceipt struct {
	Version          int       `json:"version" firestore:"version"`
	SpaceID          string    `json:"spaceId" firestore:"spaceId"`
	ParentSpaceID    string    `json:"parentSpaceId,omitempty" firestore:"parentSpaceId,omitempty"`
	Module           string    `json:"module" firestore:"module"`
	Gate             string    `json:"gate" firestore:"gate"`
	CreatorUserID    string    `json:"creatorUserId" firestore:"creatorUserId"`
	CreatorContactID string    `json:"creatorContactId" firestore:"creatorContactId"`
	OperationID      string    `json:"operationId" firestore:"operationId"`
	RequestID        string    `json:"requestId" firestore:"requestId"`
	CreatedAt        time.Time `json:"createdAt" firestore:"createdAt"`
}

// Validate checks that required fields of SystemChildReceipt are present and valid.
func (r *SystemChildReceipt) Validate() error {
	if r == nil {
		return errors.New("system child receipt is nil")
	}
	if r.Version != 1 {
		return fmt.Errorf("system child receipt: unsupported version %d", r.Version)
	}
	if r.SpaceID == "" {
		return errors.New("system child receipt: spaceId is required")
	}
	if r.Gate == "" {
		return errors.New("system child receipt: gate is required")
	}
	if r.Module == "" {
		return errors.New("system child receipt: module is required")
	}
	if r.CreatorUserID == "" {
		return errors.New("system child receipt: creatorUserId is required")
	}
	if r.CreatorContactID == "" {
		return errors.New("system child receipt: creatorContactId is required")
	}
	if r.OperationID == "" {
		return errors.New("system child receipt: operationId is required")
	}
	if r.RequestID == "" {
		return errors.New("system child receipt: requestId is required")
	}
	if r.CreatedAt.IsZero() {
		return errors.New("system child receipt: createdAt is required")
	}
	return nil
}

// SystemChildReceiptKey returns the canonical storage key for a Space's system child receipt.
func SystemChildReceiptKey(spaceID coretypes.SpaceID) *dalrecord.Key {
	namespace := dalrecord.NewKeyWithParentAndID(dbo4spaceus.NewSpaceKey(spaceID), "ext", const4spaceus.ExtensionID)
	return dalrecord.NewKeyWithParentAndID(namespace, "systemChildReceipts", "creation")
}

// ValidateSystemChildReceiptReplay validates that an existing system-created Space matches
// its durable creation receipt, creator ownership, and operation binding on replay.
func ValidateSystemChildReceiptReplay(
	ctx context.Context,
	tx dal.ReadSession,
	space dbo4spaceus.SpaceEntry,
	expectedGate string,
	expectedModule string,
	expectedCreator string,
	expectedOperation string,
	expectedRequestID string,
) (*SystemChildReceipt, error) {
	if tx == nil {
		return nil, facade.ErrUnauthorized
	}
	var receipt SystemChildReceipt
	key := SystemChildReceiptKey(space.ID)
	rec := dalrecord.NewRecordWithData(key, &receipt)
	if err := tx.Get(ctx, rec); err != nil {
		if dalrecord.IsNotFound(err) {
			return nil, fmt.Errorf("%w: missing durable system child receipt for space %s", facade.ErrUnauthorized, space.ID)
		}
		return nil, fmt.Errorf("failed to read system child receipt for space %s: %w", space.ID, err)
	}
	if err := receipt.Validate(); err != nil {
		return nil, fmt.Errorf("%w: invalid system child receipt: %v", facade.ErrUnauthorized, err)
	}

	if receipt.SpaceID != string(space.ID) {
		return nil, fmt.Errorf("%w: receipt spaceID %q != space %s", facade.ErrUnauthorized, receipt.SpaceID, space.ID)
	}
	if expectedRequestID == "" || receipt.RequestID != expectedRequestID {
		return nil, fmt.Errorf("%w: receipt requestID %q != expected %q", facade.ErrBadRequest, receipt.RequestID, expectedRequestID)
	}

	// Module check
	if expectedModule == "" || receipt.Module != expectedModule {
		return nil, fmt.Errorf("%w: receipt module %q != expected %q", contract4spaceus.ErrMismatchedModule, receipt.Module, expectedModule)
	}

	// Gate check
	if expectedGate == "" || receipt.Gate != expectedGate {
		return nil, fmt.Errorf("%w: receipt gate %q != expected %q", contract4spaceus.ErrMismatchedGate, receipt.Gate, expectedGate)
	}
	if space.Data.InviteGate != receipt.Gate {
		return nil, fmt.Errorf("%w: space gate %q != receipt gate %q", contract4spaceus.ErrMismatchedGate, space.Data.InviteGate, receipt.Gate)
	}

	// Creator check
	if expectedCreator == "" || receipt.CreatorUserID != expectedCreator {
		return nil, fmt.Errorf("%w: receipt creator %q != expected %q", contract4spaceus.ErrMismatchedCreator, receipt.CreatorUserID, expectedCreator)
	}
	if space.Data.CreatedBy != receipt.CreatorUserID {
		return nil, fmt.Errorf("%w: space createdBy %q != receipt creator %q", contract4spaceus.ErrMismatchedCreator, space.Data.CreatedBy, receipt.CreatorUserID)
	}

	// Operation check
	if expectedOperation == "" || receipt.OperationID != expectedOperation {
		return nil, fmt.Errorf("%w: receipt operation %q != expected %q", contract4spaceus.ErrMismatchedOperation, receipt.OperationID, expectedOperation)
	}

	// Intended parent check
	expectedParent, err := contract4spaceus.ResolveIntendedParentSpaceID(ctx, "")
	if err != nil {
		return nil, err
	}
	if receipt.ParentSpaceID != expectedParent {
		return nil, fmt.Errorf("%w: receipt parent %q != expected parent %q", contract4spaceus.ErrMismatchedParent, receipt.ParentSpaceID, expectedParent)
	}

	// An empty parent remains compatible with legacy phase-one receipts; the
	// generic child linker can finish them. A conflicting link is never replayable.
	if space.Data.ParentSpaceID != "" && space.Data.ParentSpaceID != receipt.ParentSpaceID {
		return nil, fmt.Errorf("%w: current space parent conflicts with creation receipt", contract4spaceus.ErrMismatchedParent)
	}

	// Restore Space.Validate on replay
	if err := space.Data.Validate(); err != nil {
		return nil, fmt.Errorf("%w: invalid space data on replay: %v", facade.ErrUnauthorized, err)
	}

	// Read canonical creator contact and verify active owner role in the same transaction
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(space.ID, "contactus", "contacts", receipt.CreatorContactID)
	var contact briefs4contactus.ContactBase
	contactRecord := dalrecord.NewRecordWithData(contactKey, &contact)
	if err := tx.Get(ctx, contactRecord); err != nil {
		if dalrecord.IsNotFound(err) {
			return nil, fmt.Errorf("%w: creator contact %s not found in space %s", facade.ErrUnauthorized, receipt.CreatorContactID, space.ID)
		}
		return nil, fmt.Errorf("failed to read creator contact for space %s: %w", space.ID, err)
	}
	if contact.Status != dbmodels.StatusActive || contact.UserID != receipt.CreatorUserID {
		return nil, fmt.Errorf("%w: creator contact %s is not active or does not match creator user %s", facade.ErrUnauthorized, receipt.CreatorContactID, receipt.CreatorUserID)
	}
	if !slices.Contains(contact.Roles, const4contactus.SpaceMemberRoleOwner) {
		return nil, fmt.Errorf("%w: creator contact %s lacks required owner role in space %s", facade.ErrUnauthorized, receipt.CreatorContactID, space.ID)
	}

	return &receipt, nil
}
