package dto4spaceus

import (
	"errors"
	"testing"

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
		{name: "company_with_title_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme"}, wantErr: false},
		{name: "request_id_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme", RequestID: "telegram:chat-1:wizard-2"}, wantErr: false},
		{name: "request_id_with_whitespace_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme", RequestID: " retry "}, wantErr: true, wantField: "requestID"},
		{name: "request_id_too_long_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme", RequestID: string(make([]byte, 101))}, wantErr: true, wantField: "requestID"},
		{name: "empty_type_rejected", request: CreateSpaceRequest{Type: ""}, wantErr: true},
		{name: "system_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeSystem, Title: "Games"}, wantErr: true, wantField: "type"},
		{name: "unknown_type_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceType("unknown"), Title: "Games"}, wantErr: true, wantField: "type"},
		{name: "friends_type_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceType("friends"), Title: "Games"}, wantErr: true, wantField: "type"},
		{name: "private_type_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceType("private"), Title: "Games"}, wantErr: true, wantField: "type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.request.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantField != "" {
				var fieldErr validation.ErrBadFieldValue
				if !errors.As(err, &fieldErr) {
					t.Fatalf("Validate() error = %T %v, want a field validation error", err, err)
				}
				if fieldErr.Field != tt.wantField {
					t.Errorf("field validation error field = %q, want %s", fieldErr.Field, tt.wantField)
				}
				if !validation.IsBadRequestError(err) {
					t.Errorf("Validate() error = %v, want a bad request validation error", err)
				}
			}
		})
	}
}
