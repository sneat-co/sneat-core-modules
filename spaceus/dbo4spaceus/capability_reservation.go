package dbo4spaceus

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// CapabilityReservationsCollection is a private child collection. It must not
// be copied into SpaceDbo: GetSpace responses expose SpaceDbo to clients.
const CapabilityReservationsCollection = "_capabilityReservations"

// CapabilityReservationDbo is durable Core Spaces authority evidence. The
// command is represented only by its digest; no raw command is persisted.
type CapabilityReservationDbo struct {
	EvidenceID    string `json:"evidenceID" firestore:"evidenceID"`
	GrantID       string `json:"grantID" firestore:"grantID"`
	CommandDigest string `json:"commandDigest" firestore:"commandDigest"`
	BindingDigest string `json:"bindingDigest" firestore:"bindingDigest"`
	Capability    string `json:"capability" firestore:"capability"`
	Purpose       string `json:"purpose" firestore:"purpose"`
	Stage         string `json:"stage" firestore:"stage"`
	ActorID       string `json:"actorID" firestore:"actorID"`
	// RequiredRoles is empty for the legacy membership-only capability
	// reservation. A non-empty, sorted set is a role-aware reservation whose
	// current role membership must be rechecked by the authority service.
	RequiredRoles []string `json:"requiredRoles,omitempty" firestore:"requiredRoles,omitempty"`
	// RequiresExistingCapability distinguishes reservations which must never
	// enable a missing Space module. It is omitted for legacy evidence, whose
	// original enable-on-reserve behavior and binding digest remain unchanged.
	RequiresExistingCapability bool      `json:"requiresExistingCapability,omitzero,omitempty" firestore:"requiresExistingCapability,omitempty"`
	IssuedAt                   time.Time `json:"issuedAt" firestore:"issuedAt"`
	ExpiresAt                  time.Time `json:"expiresAt" firestore:"expiresAt"`
	TTLNanoseconds             int64     `json:"ttlNanoseconds" firestore:"ttlNanoseconds"`
	SpaceRevision              int       `json:"spaceRevision" firestore:"spaceRevision"`
}

// Validate rejects incomplete durable authority evidence. Expired evidence is
// valid historical state and is renewed or rejected by the authority service.
func (v CapabilityReservationDbo) Validate() error {
	for _, field := range []struct{ name, value string }{
		{"evidenceID", v.EvidenceID}, {"grantID", v.GrantID}, {"commandDigest", v.CommandDigest},
		{"bindingDigest", v.BindingDigest}, {"capability", v.Capability}, {"purpose", v.Purpose},
		{"stage", v.Stage}, {"actorID", v.ActorID},
	} {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("capability reservation %s is required", field.name)
		}
	}
	if v.IssuedAt.IsZero() || v.ExpiresAt.IsZero() || !v.ExpiresAt.After(v.IssuedAt) ||
		v.TTLNanoseconds <= 0 || v.TTLNanoseconds > int64(5*time.Minute) || v.SpaceRevision < 1 {
		return fmt.Errorf("capability reservation has invalid lifecycle evidence")
	}
	if !v.ExpiresAt.Equal(v.IssuedAt.Add(time.Duration(v.TTLNanoseconds))) {
		return fmt.Errorf("capability reservation expiry does not match its TTL")
	}
	for index, role := range v.RequiredRoles {
		if strings.TrimSpace(role) == "" || (index > 0 && role < v.RequiredRoles[index-1]) {
			return fmt.Errorf("capability reservation has invalid required roles")
		}
	}
	if len(v.RequiredRoles) != len(slices.Compact(append([]string(nil), v.RequiredRoles...))) {
		return fmt.Errorf("capability reservation has duplicate required roles")
	}
	return nil
}

// CapabilityReservationEntry is a private evidence record under one space.
type CapabilityReservationEntry = record.DataWithID[string, *CapabilityReservationDbo]

// NewCapabilityReservationEntry makes an opaque deterministic document key
// from a digest; the raw command never appears in its path.
func NewCapabilityReservationEntry(spaceID coretypes.SpaceID, commandKey string) CapabilityReservationEntry {
	key := record.NewKeyWithParentAndID(NewSpaceKey(spaceID), CapabilityReservationsCollection, commandKey)
	return record.NewDataWithID(commandKey, key, new(CapabilityReservationDbo))
}
