package dto4spaceus

import "github.com/sneat-co/sneat-go-core/coretypes"

// MySpace is a Space that the caller is a member of.
type MySpace struct {
	ID   coretypes.SpaceID   `json:"id"`
	Type coretypes.SpaceType `json:"type"`
	// Title is empty for a personal or family Space that was never named.
	Title string `json:"title"`
	// TimeZone is the IANA name of the Space's time zone, if it has one.
	TimeZone string `json:"timeZone,omitempty"`
}

// MySpacesResponse lists the caller's Spaces, ordered by title and then ID.
type MySpacesResponse struct {
	Spaces []MySpace `json:"spaces"`
}
