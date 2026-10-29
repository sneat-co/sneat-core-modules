package facade4spaceus

import (
	"sync"

	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
)

// spaceDataRegistry holds what DeleteSpace needs to know about the modules
// loaded in this process. There is no global extension registry in
// sneat-go-core: the host composition root holds the []extension.Config it
// registers, so it must declare that set here with DeclareHostExtensions.
var spaceDataRegistry = struct {
	sync.RWMutex
	participants map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant
	// required lists modules that need a participant regardless of what a
	// Space's records show (host-declared extensions plus modules declared
	// by RequireSpaceDataCleanup).
	required map[coretypes.ExtID]bool
	// hostDeclared is set once the host has declared its extensions. Until
	// then DeleteSpace refuses: the set of loaded modules is unknown.
	hostDeclared  bool
	invitesReader contract4spaceus.PendingSpaceInvitesReader
}{
	participants: make(map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant),
	required:     make(map[coretypes.ExtID]bool),
}

// RegisterSpaceDataCleanupParticipant registers the cleanup participant of a
// module. Every module a host loads must register either a real participant or
// contract4spaceus.NoSpaceData(); DeleteSpace refuses while any required or
// discovered module has neither. Registering again replaces the participant.
func RegisterSpaceDataCleanupParticipant(moduleID coretypes.ExtID, participant contract4spaceus.SpaceDataCleanupParticipant) {
	if moduleID == "" {
		panic("RegisterSpaceDataCleanupParticipant: moduleID is empty")
	}
	if participant == nil {
		panic("RegisterSpaceDataCleanupParticipant: participant is nil")
	}
	spaceDataRegistry.Lock()
	defer spaceDataRegistry.Unlock()
	spaceDataRegistry.participants[moduleID] = participant
}

// RequireSpaceDataCleanup marks modules that may store Space data without an
// extension config of their own (for example windowus' "windows" records), so
// DeleteSpace always asks their participant. It does not count as the host
// declaration.
func RequireSpaceDataCleanup(moduleIDs ...coretypes.ExtID) {
	spaceDataRegistry.Lock()
	defer spaceDataRegistry.Unlock()
	for _, moduleID := range moduleIDs {
		if moduleID == "" {
			panic("RequireSpaceDataCleanup: moduleID is empty")
		}
		spaceDataRegistry.required[moduleID] = true
	}
}

// DeclareHostExtensions is called exactly once by the host composition root,
// before it serves requests, with every extension it registers (core and
// non-core alike). Each one then needs a cleanup participant before any Space
// can be deleted. The declaration opens deletion, so a second call panics: a
// partial first declaration must never silently open it. Modules that write
// Space data only from another service sharing the database are not loaded
// here; the host adds them with RequireSpaceDataCleanup before declaring.
func DeclareHostExtensions(configs ...extension.Config) {
	ids := make([]coretypes.ExtID, 0, len(configs))
	for _, config := range configs {
		if config == nil {
			panic("DeclareHostExtensions: nil extension config")
		}
		ids = append(ids, config.ID())
	}
	spaceDataRegistry.Lock()
	declared := spaceDataRegistry.hostDeclared
	spaceDataRegistry.Unlock()
	if declared {
		panic("DeclareHostExtensions: host extensions are already declared")
	}
	RequireSpaceDataCleanup(ids...)
	spaceDataRegistry.Lock()
	defer spaceDataRegistry.Unlock()
	spaceDataRegistry.hostDeclared = true
}

// RegisterPendingSpaceInvitesReader wires the reader DeleteSpace uses to
// refuse a Space that still has pending invites. invitus.Extension() registers
// facade4invitus.NewSpaceInvites(). Without a reader DeleteSpace refuses with
// DeleteSpaceCodeInvitesUnverified.
func RegisterPendingSpaceInvitesReader(reader contract4spaceus.PendingSpaceInvitesReader) {
	if reader == nil {
		panic("RegisterPendingSpaceInvitesReader: reader is nil")
	}
	spaceDataRegistry.Lock()
	defer spaceDataRegistry.Unlock()
	spaceDataRegistry.invitesReader = reader
}

// spaceDataRegistrySnapshot is a consistent copy taken once per transaction
// attempt.
type spaceDataRegistrySnapshot struct {
	participants  map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant
	required      []coretypes.ExtID
	hostDeclared  bool
	invitesReader contract4spaceus.PendingSpaceInvitesReader
}

func snapshotSpaceDataRegistry() spaceDataRegistrySnapshot {
	spaceDataRegistry.RLock()
	defer spaceDataRegistry.RUnlock()
	snapshot := spaceDataRegistrySnapshot{
		participants:  make(map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant, len(spaceDataRegistry.participants)),
		hostDeclared:  spaceDataRegistry.hostDeclared,
		invitesReader: spaceDataRegistry.invitesReader,
	}
	for id, participant := range spaceDataRegistry.participants {
		snapshot.participants[id] = participant
	}
	for id := range spaceDataRegistry.required {
		snapshot.required = append(snapshot.required, id)
	}
	return snapshot
}
