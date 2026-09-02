package dto4spaceus

// ValidSpaceRequest returns a SpaceRequest that actually passes Validate().
//
// The spaceID deliberately has no hyphens: coretypes.NewSpaceKey PANICS on
// them, so the previous "test-space-id" was never a valid space ID -- it only
// looked valid while SpaceRequest.Validate() checked emptiness alone. Consumers
// across the fleet build their own request fixtures on this helper, so it must
// stay a genuinely valid value.
func ValidSpaceRequest() SpaceRequest {
	return SpaceRequest{
		SpaceID: "testspaceid",
	}
}
