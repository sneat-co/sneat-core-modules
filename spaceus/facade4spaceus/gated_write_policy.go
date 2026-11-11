// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// Re-export GatedWrite types and functions for facade callers.
type (
	GatedWriteParams                = contract4spaceus.GatedWriteParams
	GatedWriteAuthorizer            = contract4spaceus.GatedWriteAuthorizer
	GatedWriteAuthorizerFunc        = contract4spaceus.GatedWriteAuthorizerFunc
	SpaceLinkPayload                = contract4spaceus.SpaceLinkPayload
	ChildSpaceLifecycleWritePayload = contract4spaceus.ChildSpaceLifecycleWritePayload
)

const (
	WriteActionCreateChildSpace           = contract4spaceus.WriteActionCreateChildSpace
	WriteActionTransitionChildSpaceStatus = contract4spaceus.WriteActionTransitionChildSpaceStatus
	WriteActionEnrollSpaceLegacyLineage   = contract4spaceus.WriteActionEnrollSpaceLegacyLineage
	WriteActionAddMetric                  = contract4spaceus.WriteActionAddMetric
	WriteActionRemoveMetrics              = contract4spaceus.WriteActionRemoveMetrics
	WriteActionUpdateRelated              = contract4spaceus.WriteActionUpdateRelated
	WriteActionRefuseToJoinSpace          = contract4spaceus.WriteActionRefuseToJoinSpace
	WriteActionLeaveSpace                 = contract4spaceus.WriteActionLeaveSpace
	WriteActionDeleteSpace                = contract4spaceus.WriteActionDeleteSpace
	WriteActionCreateInvite               = contract4spaceus.WriteActionCreateInvite
	WriteActionCreateInviteLink           = contract4spaceus.WriteActionCreateInviteLink
	WriteActionCreateMassInvite           = contract4spaceus.WriteActionCreateMassInvite
	WriteActionRevokeInvites              = contract4spaceus.WriteActionRevokeInvites
	WriteActionUpdateSpaceTitle           = contract4spaceus.WriteActionUpdateSpaceTitle
	WriteActionClaimPublicSlug            = contract4spaceus.WriteActionClaimPublicSlug
	WriteActionRenamePublicSlug           = contract4spaceus.WriteActionRenamePublicSlug
	WriteActionRegisterSpace              = contract4spaceus.WriteActionRegisterSpace
	WriteActionSetSpaceTimezone           = contract4spaceus.WriteActionSetSpaceTimezone
	WriteActionLinkSpace                  = contract4spaceus.WriteActionLinkSpace
	WriteActionUnlinkSpace                = contract4spaceus.WriteActionUnlinkSpace
)

func OptInGateWritePolicy(gate string, authorizer GatedWriteAuthorizer) error {
	return contract4spaceus.OptInGateWritePolicy(gate, authorizer)
}

func IsGateOptedIn(gate string) bool {
	return contract4spaceus.IsGateOptedIn(gate)
}

func GetGatedWriteAuthorizer(gate string) (GatedWriteAuthorizer, bool) {
	return contract4spaceus.GetGatedWriteAuthorizer(gate)
}

func WithGatedWriteAuthorizer(ctx context.Context, auth GatedWriteAuthorizer) context.Context {
	return contract4spaceus.WithGatedWriteAuthorizer(ctx, auth)
}

func WithOptedInGate(ctx context.Context, gate string, authorizer GatedWriteAuthorizer) context.Context {
	return contract4spaceus.WithOptedInGate(ctx, gate, authorizer)
}

func GatedWriteAuthorizerFromContext(ctx context.Context) (GatedWriteAuthorizer, bool) {
	return contract4spaceus.GatedWriteAuthorizerFromContext(ctx)
}

func CheckGatedWrite(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
	return contract4spaceus.CheckGatedWrite(ctx, tx, params)
}

// CheckSpaceGatedWrite is a helper for checking write permissions on a space.
func CheckSpaceGatedWrite(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID, gate string, action string, actorUserID string, payload any) error {
	return CheckGatedWrite(ctx, tx, GatedWriteParams{
		SpaceID:      spaceID,
		Gate:         gate,
		Action:       action,
		ActorUserID:  actorUserID,
		TargetUserID: actorUserID,
		Payload:      payload,
	})
}
