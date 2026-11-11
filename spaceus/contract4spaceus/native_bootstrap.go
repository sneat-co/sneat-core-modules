// Copyright 2026 Sneat.app

package contract4spaceus

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// BootstrapReservedSpaceRequest specifies the parameters for in-process trusted bootstrap.
// Client DTOs, tokens, headers, or DAL bypasses never supply or authorize this request.
type BootstrapReservedSpaceRequest struct {
	SpaceID         coretypes.SpaceID   `json:"spaceId"`
	Gate            string              `json:"gate"`
	SpaceType       coretypes.SpaceType `json:"spaceType"`
	Marker          string              `json:"marker"`
	Title           string              `json:"title"`
	OwnerUserID     string              `json:"ownerUserId"`
	ReservedUserID  string              `json:"reservedUserId"`
	SystemContactID string              `json:"systemContactId"`
	SystemRoles     []string            `json:"systemRoles"`
}

// Validate checks that all required bootstrap parameters are present and conform to
// native requirements (exact company type, non-empty gate and marker, valid IDs).
func (r *BootstrapReservedSpaceRequest) Validate() error {
	if r == nil {
		return errors.New("bootstrap request is nil")
	}
	if strings.TrimSpace(string(r.SpaceID)) == "" {
		return errors.New("space ID is required")
	}
	if err := coretypes.ValidateSpaceID(r.SpaceID); err != nil {
		return fmt.Errorf("invalid space ID: %w", err)
	}
	if strings.TrimSpace(r.Gate) == "" {
		return errors.New("gate is required")
	}
	if r.SpaceType != coretypes.SpaceTypeCompany {
		return fmt.Errorf("bootstrap requires company space type, got %q", r.SpaceType)
	}
	if strings.TrimSpace(r.Marker) == "" {
		return errors.New("marker is required")
	}
	if strings.TrimSpace(r.OwnerUserID) == "" {
		return errors.New("owner user ID is required")
	}
	if strings.TrimSpace(r.ReservedUserID) == "" {
		return errors.New("reserved user ID is required")
	}
	if r.OwnerUserID == r.ReservedUserID {
		return errors.New("owner user ID and reserved user ID must be distinct")
	}
	if strings.TrimSpace(r.SystemContactID) == "" {
		return errors.New("system contact ID is required")
	}
	if len(r.SystemRoles) == 0 {
		return errors.New("at least one system role is required")
	}
	return nil
}

// BootstrapReservedSpaceResult describes the outcome of bootstrap.
type BootstrapReservedSpaceResult struct {
	SpaceID         coretypes.SpaceID
	ReservedUserID  string
	SystemContactID string
	Created         bool
	Replayed        bool
}

// ContactusBootstrapContributor is a neutral interface for Contactus to provide
// space and contact records during bootstrap without reverse imports.
type ContactusBootstrapContributor interface {
	BuildBootstrapContactRecords(
		spaceID coretypes.SpaceID,
		ownerUserID string,
		reservedUserID string,
		systemContactID string,
		systemRoles []string,
		createdAt time.Time,
	) (records []record.Record, err error)
}
