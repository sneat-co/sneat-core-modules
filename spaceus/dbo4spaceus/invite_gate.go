package dbo4spaceus

import (
	"errors"
	"fmt"
	"regexp"
)

// MaxInviteGateLength caps SpaceDbo.InviteGate (and the copy invitus stamps
// on each invite, dbo4invitus.InviteDbo.Gate).
const MaxInviteGateLength = 64

// inviteGatePattern accepts short dotted product-flow names such as
// "datatug.project_join": lower-case letters, digits, '_' and '-', in
// '.'-separated segments that each start with a letter or digit.
var inviteGatePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*(\.[a-z0-9][a-z0-9_-]*)*$`)

// ValidateInviteGate checks an invite gate value. Empty means ungated and is
// valid.
func ValidateInviteGate(gate string) error {
	if gate == "" {
		return nil
	}
	if len(gate) > MaxInviteGateLength {
		return fmt.Errorf("should be at most %d characters", MaxInviteGateLength)
	}
	if !inviteGatePattern.MatchString(gate) {
		return errors.New(`should be a dotted lower-case name such as "datatug.project_join"`)
	}
	return nil
}
