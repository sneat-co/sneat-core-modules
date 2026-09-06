package facade4linkage

import (
	"fmt"

	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ValidateCallerSuppliedItemRef refuses a related-item reference that a CLIENT
// supplied and that names a space other than the one the request is authorized
// for.
//
// # Why this exists, and why it is not one of the two guards that already looked
// like it would do
//
// Two live product write paths build dbo4linkage.ItemRefs straight from
// caller-supplied ids and persist them -- contactus's create_contact (the
// `related` map) and calendarius's happening_contact_add/remove. Neither was
// gated, so a caller could assert a relationship into an arbitrary contact in an
// arbitrary Space. Today that is a data-integrity defect (forged refs persist and
// render as phantom roster entries). It becomes a self-service authorization
// grant the moment a Window is derived from such a link.
//
//   - dbo4linkage's validateWithSpaceID does not help: it rejects only an
//     "@"-suffix EQUAL to the record's own space -- the redundant same-space case,
//     not the foreign one that is the attack -- and its only caller is a test.
//   - classifyRelatedItemRef, this package's own guard, rejects every different
//     non-empty space. That is right for the generic linkage route, but wiring it
//     into the STORAGE layer would also forbid the legitimate cross-Space link a
//     Window depends on, which is a foreign ref by definition. It would not
//     secure that feature; it would prevent it.
//
// # The rule: gate by PROVENANCE, not by space
//
// The question "may this caller reference THIS space?" needs a two-sided,
// server-confirmed authorization that does not exist yet. This function does not
// ask it, because for caller-supplied input the answer is uniformly NO:
//
//	Policy may pre-authorise admitting new people; it may never pre-authorise
//	attaching to an existing record.
//
// A client naming a foreign space IS attaching to an existing record in a Space
// it holds no authority in, so it is refused unconditionally -- no per-space
// policy required, which is exactly why this can ship before that machinery
// exists.
//
// # The boundary this must not cross
//
// Call this where UNTRUSTED INPUT ENTERS -- the facade that decodes a request --
// and NEVER from dbo4linkage's storage helpers (AddRelationshipAndID,
// WithRelated.Validate). Those stay deliberately permissive so that a future
// server-side link flow, which has confirmed authority in BOTH Spaces, can write
// the foreign refs it legitimately owns through its own path. Gating the storage
// layer instead would close this hole and that feature at the same time. The
// name says "CallerSupplied" so that a call site in the wrong layer reads as the
// mistake it is.
//
// A spaceless "/ext/" ref (a trailing "@") is refused here too. It is authorized
// elsewhere by a per-record ACL (authorizeSpacelessRelatedWrite), and neither of
// these product paths loads or checks one -- so on these paths it fails closed.
//
// Refusals wrap facade.ErrForbidden, which maps to HTTP 403. A policy refusal
// must not answer 401: SPAs read that as an expired token and sign the user out.
func ValidateCallerSuppliedItemRef(spaceID coretypes.SpaceID, ref dbo4linkage.ItemRef) error {
	spaceless, err := classifyRelatedItemRef(spaceID, ref)
	if err != nil {
		// classifyRelatedItemRef reports a foreign space. Re-wrap it as a
		// forbidden policy refusal, naming the offending ref.
		return fmt.Errorf(
			"%w: related item ref %q names a space outside the authorized request space %q;"+
				" a cross-space link cannot be asserted by the caller",
			facade.ErrForbidden, ref.ItemID, spaceID)
	}
	if spaceless {
		return fmt.Errorf(
			"%w: related item ref %q resolves to the spaceless /ext/ namespace,"+
				" which this path cannot authorize",
			facade.ErrForbidden, ref.ItemID)
	}
	if ref.SubPath != "" {
		return fmt.Errorf(
			"%w: related item ref %q names an embedded subpath; caller-supplied paths require an owner resolver",
			facade.ErrForbidden, ref.ID())
	}
	return nil
}

// ValidateCallerSuppliedRelatedRefs applies ValidateCallerSuppliedItemRef to
// every entry of a caller-supplied `related` map, so a product path can gate a
// whole request body in one call. See that function for the rule and for the
// layer this must be called from.
func ValidateCallerSuppliedRelatedRefs(spaceID coretypes.SpaceID, related dbo4linkage.RelatedModules) error {
	model := dbo4linkage.WithRelated{Related: related}
	if err := model.ValidateRelated(nil); err != nil {
		return err
	}
	for moduleID, collections := range related {
		for collectionID, items := range collections {
			for itemID, item := range items {
				ref := dbo4linkage.ItemRef{
					ExtID:      coretypes.ExtID(moduleID),
					Collection: collectionID,
					ItemID:     itemID,
				}
				if err := ValidateCallerSuppliedItemRef(spaceID, ref); err != nil {
					return fmt.Errorf("related.%s.%s.%s: %w", moduleID, collectionID, itemID, err)
				}
				if item == nil {
					return fmt.Errorf("related.%s.%s.%s: nil related item", moduleID, collectionID, itemID)
				}
				for subPath := range item.SubPaths {
					childRef := ref
					childRef.SubPath = subPath
					if err := ValidateCallerSuppliedItemRef(spaceID, childRef); err != nil {
						return fmt.Errorf("related.%s.%s.%s.subPaths[%s]: %w", moduleID, collectionID, itemID, subPath, err)
					}
				}
			}
		}
	}
	return nil
}
