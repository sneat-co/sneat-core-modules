package dto4spaceus

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

func TestCreateSpaceRequest_Validate(t *testing.T) {
	tests := []struct {
		name      string
		request   CreateSpaceRequest
		wantErr   bool
		wantField string
	}{
		{name: "family_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeFamily}, wantErr: false},
		{name: "group_with_title_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, Title: "Friday regulars"}, wantErr: false},
		{name: "group_general_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, GroupKind: const4spaceus.GroupKindGeneral, Title: "General"}},
		{name: "group_friends_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, GroupKind: const4spaceus.GroupKindFriends, Title: "Friends"}},
		{name: "group_event_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, GroupKind: const4spaceus.GroupKindEvent, Title: "Event"}},
		{name: "group_housemates_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, GroupKind: const4spaceus.GroupKindHousemates, Title: "Our home"}},
		{name: "unknown_group_kind_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, GroupKind: "house", Title: "Our home"}, wantErr: true, wantField: "groupKind"},
		{name: "group_kind_on_family_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeFamily, GroupKind: const4spaceus.GroupKindHousemates}, wantErr: true, wantField: "groupKind"},
		{name: "company_with_title_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme"}, wantErr: false},
		{name: "request_id_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme", RequestID: "telegram:chat-1:wizard-2"}, wantErr: false},
		{name: "request_id_with_whitespace_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme", RequestID: " retry "}, wantErr: true, wantField: "requestID"},
		{name: "request_id_too_long_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme", RequestID: string(make([]byte, 101))}, wantErr: true, wantField: "requestID"},
		{name: "empty_type_rejected", request: CreateSpaceRequest{Type: ""}, wantErr: true, wantField: "type"},
		{name: "system_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeSystem, Title: "Games"}, wantErr: true, wantField: "type"},
		{name: "unknown_type_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceType("unknown"), Title: "Games"}, wantErr: true, wantField: "type"},
		{name: "friends_type_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceType("friends"), Title: "Games"}, wantErr: true, wantField: "type"},
		{name: "private_type_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceType("private"), Title: "Games"}, wantErr: true, wantField: "type"},
		{name: "group_without_title_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeGroup}, wantErr: true, wantField: "title"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.request.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantField != "" {
				if !validation.IsBadRequestError(err) {
					t.Errorf("Validate() error = %v, want a bad request validation error", err)
				}
				validation.MustBeFieldError(t, err, tt.wantField)
			}
		})
	}
}
