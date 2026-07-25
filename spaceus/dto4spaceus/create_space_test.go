package dto4spaceus

import (
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
)

func TestCreateSpaceRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		request CreateSpaceRequest
		wantErr bool
	}{
		{name: "family_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeFamily}, wantErr: false},
		{name: "company_with_title_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme"}, wantErr: false},
		{name: "request_id_ok", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme", RequestID: "telegram:chat-1:wizard-2"}, wantErr: false},
		{name: "request_id_with_whitespace_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme", RequestID: " retry "}, wantErr: true},
		{name: "request_id_too_long_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Acme", RequestID: string(make([]byte, 101))}, wantErr: true},
		{name: "empty_type_rejected", request: CreateSpaceRequest{Type: ""}, wantErr: true},
		{name: "system_rejected", request: CreateSpaceRequest{Type: coretypes.SpaceTypeSystem, Title: "Games"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.request.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
