package dbo4invitus

import "testing"

func TestInviteBase_Validate(t *testing.T) {
	from := InviteFrom{
		InviteContact: InviteContact{
			UserID:    "user_a",
			ContactID: "contact_a",
			Title:     "Adult A",
		},
	}
	tests := []struct {
		name    string
		invite  InviteBase
		wantErr bool
	}{
		{
			name:    "empty_type",
			invite:  InviteBase{Channel: "link", From: from},
			wantErr: true,
		},
		{
			name:    "unknown_type",
			invite:  InviteBase{Type: "unknown", Channel: "link", From: from},
			wantErr: true,
		},
		{ // Regression guard: personal invites still require `to`
			name:    "personal_without_to",
			invite:  InviteBase{Type: InviteTypePersonal, Channel: "email", From: from},
			wantErr: true,
		},
		{ // Regression guard: mass invites still can not have `to`
			name: "mass_with_to",
			invite: InviteBase{Type: InviteTypeMass, Channel: "link", From: from,
				To: &InviteTo{InviteContact: InviteContact{Channel: "link"}}},
			wantErr: true,
		},
		{
			name:    "mass_without_to",
			invite:  InviteBase{Type: InviteTypeMass, Channel: "link", From: from},
			wantErr: false,
		},
		{ // A space friendship invite is a link-style invite: `to` is optional
			name:    "space_friendship_without_to",
			invite:  InviteBase{Type: InviteTypeSpaceFriendship, Channel: "link", From: from},
			wantErr: false,
		},
		{
			name: "space_friendship_with_to",
			invite: InviteBase{Type: InviteTypeSpaceFriendship, Channel: "link", From: from,
				To: &InviteTo{InviteContact: InviteContact{Channel: "link"}}},
			wantErr: false,
		},
		{
			name:    "space_friendship_without_from",
			invite:  InviteBase{Type: InviteTypeSpaceFriendship, Channel: "link"},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.invite.Validate(); (err != nil) != tt.wantErr {
				t.Errorf("InviteBase.Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
