package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// ReadHistory evaluates either a single direct ResourceID or a bounded filtered
// page in the single supplied dal.ReadTransaction. Unauthorized direct items
// and nonexistent items return the identical ErrHistoryNotFound error; private
// items are excluded from both Items and EarlierSummaries.
func (s *NativeHistoryService) ReadHistory(
	ctx context.Context,
	tx dal.ReadTransaction,
	request contract4spaceus.ReadHistoryRequest,
) (contract4spaceus.ReadHistoryResult, error) {
	var zero contract4spaceus.ReadHistoryResult
	if s == nil || ctx == nil || isTypedNilReadTransaction(tx) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if coretypes.ValidateSpaceID(request.SpaceID) != nil {
		return zero, fmt.Errorf("%w: invalid spaceID", facade.ErrBadRequest)
	}
	if !validNativeReadTransaction(ctx, tx, request.SpaceID) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if strings.TrimSpace(request.ViewerUID) == "" {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if request.ExpectedLineageID != "" && !contract4spaceus.IsCanonicalSpaceLineageID(request.ExpectedLineageID) {
		return zero, fmt.Errorf("%w: invalid expectedLineageId", facade.ErrBadRequest)
	}
	if request.PageSize < 0 || request.PageSize > contract4spaceus.MaxHistoryPageSize {
		return zero, fmt.Errorf("%w: pageSize must be between 0 and %d", facade.ErrBadRequest, contract4spaceus.MaxHistoryPageSize)
	}
	for _, k := range request.Kinds {
		if _, err := s.policyForKind(k); err != nil {
			return zero, err
		}
	}
	if isNilHistoryParticipant(s.sourceParticipant) {
		return zero, fmt.Errorf("%w: source participant is required for history reads", contract4spaceus.ErrHistoryStaleAuthority)
	}

	directMode := strings.TrimSpace(request.ResourceID) != ""
	if directMode {
		if err := dbo4spaceus.ValidateHistoryDocToken("resourceID", request.ResourceID); err != nil {
			return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
		}
	}

	now := s.effectiveNow(request.Now)
	mode := request.Mode
	if mode == "" {
		mode = contract4spaceus.HistoryReadModeGroup
	}
	if mode != contract4spaceus.HistoryReadModeGroup && mode != contract4spaceus.HistoryReadModePersonalOwner {
		return zero, fmt.Errorf("%w: invalid read mode %q", facade.ErrBadRequest, mode)
	}

	viewerUser, uErr := s.readActiveUserInSession(ctx, tx, request.ViewerUID)
	if uErr != nil {
		if directMode && isAccessDenialError(uErr) {
			return zero, contract4spaceus.ErrHistoryNotFound
		}
		return zero, uErr
	}
	viewerContinuity := viewerUser.Data.AccountContinuityID

	isPersonalOwner := mode == contract4spaceus.HistoryReadModePersonalOwner
	subjectKind := request.SubjectKind
	if subjectKind == "" {
		subjectKind = contract4spaceus.PrivateMembershipSubjectMember
	}

	var targetLineageID string
	var targetLifecycleEpoch string
	var viewerAdmission dbo4spaceus.HistoryAdmissionDbo
	retainedHistoricalLineage := false

	snap, snapErr := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if snapErr == nil && (request.ExpectedLineageID == "" || snap.LineageID == request.ExpectedLineageID) {
		if snap.Status == dbmodels.StatusArchived && !request.AllowArchivedSpace {
			if directMode {
				return zero, contract4spaceus.ErrHistoryNotFound
			}
			return zero, contract4spaceus.ErrHistoryForbidden
		}
		targetLineageID = snap.LineageID
		targetLifecycleEpoch = snap.LifecycleEpoch

		if isPersonalOwner {
			if _, _, pErr := s.verifyPersonalOwnerWithContinuityInSession(ctx, tx, request.ViewerUID, request.SpaceID, targetLineageID, request.AllowArchivedSpace); pErr != nil {
				if directMode && isAccessDenialError(pErr) {
					return zero, contract4spaceus.ErrHistoryNotFound
				}
				return zero, pErr
			}
		} else {
			if isNilHistoryParticipant(s.membershipAuthority) {
				return zero, contract4spaceus.ErrPrivateMembershipUnavailable
			}
			proof, pErr := s.membershipAuthority.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
				SpaceID:                     request.SpaceID,
				ExpectedLineageID:           targetLineageID,
				ActorUID:                    request.ViewerUID,
				ExpectedAccountContinuityID: viewerContinuity,
				SubjectKind:                 subjectKind,
				RequiredRole:                request.RequiredRole,
				RequireLineage:              true,
				AllowArchivedSpace:          request.AllowArchivedSpace,
			})
			if pErr != nil {
				if directMode && isAccessDenialError(pErr) {
					return zero, contract4spaceus.ErrHistoryNotFound
				}
				return zero, pErr
			}
			adm, aErr := s.readVerifiedActiveAdmissionInSession(ctx, tx, request.SpaceID, targetLineageID, proof)
			if aErr != nil {
				if directMode && isAccessDenialError(aErr) {
					return zero, contract4spaceus.ErrHistoryNotFound
				}
				return zero, aErr
			}
			viewerAdmission = adm
		}
	} else if request.ExpectedLineageID != "" &&
		(snapErr == nil || dalrecord.IsNotFound(snapErr)) {
		// Retained historical lineage read after Space recreation or Space removal:
		// verify retained HistoryLineageDbo anchor and strict original-owner or
		// original-contributor account continuity in the same transaction.
		anchorKey := dbo4spaceus.NewHistoryLineageKey(request.SpaceID, request.ExpectedLineageID)
		var anchor dbo4spaceus.HistoryLineageDbo
		anchorRec := dalrecord.NewRecordWithData(anchorKey, &anchor)
		if aErr := tx.Get(ctx, anchorRec); aErr != nil {
			if dalrecord.IsNotFound(aErr) {
				if snapErr != nil {
					return zero, snapErr
				}
				if directMode {
					return zero, contract4spaceus.ErrHistoryNotFound
				}
				return zero, contract4spaceus.ErrSpaceLineageMismatch
			}
			return zero, aErr
		}
		if vErr := anchor.Validate(); vErr != nil || anchor.LineageID != request.ExpectedLineageID || anchor.SpaceID != request.SpaceID {
			return zero, contract4spaceus.ErrSpaceLineageUnavailable
		}

		if isPersonalOwner {
			if anchor.SpaceType != coretypes.SpaceTypePersonal ||
				anchor.OriginOwnerUID != request.ViewerUID ||
				anchor.OriginOwnerAccountContinuityID == "" ||
				anchor.OriginOwnerAccountContinuityID != viewerContinuity {
				if directMode {
					return zero, contract4spaceus.ErrHistoryNotFound
				}
				return zero, contract4spaceus.ErrHistoryForbidden
			}
		} else {
			provenHistoricalContributor, hErr := s.hasHistoricalLineageContinuityInSession(ctx, tx, request.SpaceID, request.ExpectedLineageID, request.ViewerUID, viewerContinuity)
			if hErr != nil {
				return zero, hErr
			}
			if !provenHistoricalContributor {
				if directMode {
					return zero, contract4spaceus.ErrHistoryNotFound
				}
				return zero, contract4spaceus.ErrHistoryForbidden
			}
		}
		retainedHistoricalLineage = true
		targetLineageID = anchor.LineageID
	} else {
		return zero, snapErr
	}

	grantCache := make(map[string]bool)
	hasActiveGrantFrom := func(contributorUID, contributorContinuity string) (bool, error) {
		cacheKey := contributorUID + ":" + contributorContinuity
		if allowed, cached := grantCache[cacheKey]; cached {
			return allowed, nil
		}
		slotID := dbo4spaceus.HistoryPairAdmissionSlotID(contributorUID, request.ViewerUID, viewerAdmission.AdmissionID)
		grantKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, targetLineageID, dbo4spaceus.HistoryGrantsCollection, slotID)
		var g dbo4spaceus.HistoryGrantDbo
		gRec := dalrecord.NewRecordWithData(grantKey, &g)
		if gErr := tx.Get(ctx, gRec); gErr != nil {
			if dalrecord.IsNotFound(gErr) {
				grantCache[cacheKey] = false
				return false, nil
			}
			return false, gErr
		}
		active := gRec.Exists() &&
			g.Status == contract4spaceus.HistoryGrantActive &&
			g.LineageID == targetLineageID &&
			g.ContributorUID == contributorUID &&
			g.ContributorAccountContinuityID == contributorContinuity &&
			g.ViewerUID == request.ViewerUID &&
			g.ViewerAccountContinuityID == viewerContinuity &&
			g.ViewerAdmissionID == viewerAdmission.AdmissionID
		grantCache[cacheKey] = active
		return active, nil
	}

	evaluateResource := func(res *dbo4spaceus.HistoryResourceDbo) (view *contract4spaceus.HistoryItemView, countAsEarlierShared bool, err error) {
		if res == nil || res.LineageID != targetLineageID {
			return nil, false, nil
		}
		if len(request.Kinds) > 0 && !slices.Contains(request.Kinds, res.Kind) {
			return nil, false, nil
		}
		policy, pErr := s.policyForKind(res.Kind)
		if pErr != nil {
			return nil, false, nil
		}
		if !isPersonalOwner && !retainedHistoricalLineage && subjectKind == contract4spaceus.PrivateMembershipSubjectRoleHolder && !policy.AllowRoleHolderRead {
			return nil, false, nil
		}
		if res.Status == contract4spaceus.HistoryResourceStatusQuarantined {
			return nil, false, nil
		}

		windowStart := viewerAdmission.AdmittedAt.Add(-policy.NewMemberHistoryWindow)

		if res.Status == contract4spaceus.HistoryResourceStatusTombstoned || res.Tombstone != nil {
			if !retainedHistoricalLineage &&
				res.Tombstone != nil &&
				res.Tombstone.Kind == contract4spaceus.HistoryTombstoneErasedContributor &&
				policy.RetainErasureSlotNotice &&
				!isPersonalOwner &&
				!res.CreatedAt.Before(windowStart) {
				placeholder := res.Tombstone.Placeholder
				if placeholder == "" {
					placeholder = contract4spaceus.ErasedContributorPlaceholderText
				}
				return &contract4spaceus.HistoryItemView{
					SpaceID:           res.SpaceID,
					LineageID:         res.LineageID,
					ResourceID:        res.ResourceID,
					Kind:              res.Kind,
					CreatedAt:         res.CreatedAt,
					ErasedPlaceholder: true,
					PlaceholderText:   placeholder,
					AuthorityVersion:  res.AuthorityVersion,
				}, false, nil
			}
			return nil, false, nil
		}

		// Surviving active resource: author check requires BOTH UID AND AccountContinuityID match!
		isOriginalAuthor := res.ContributorUID == request.ViewerUID &&
			res.ContributorAccountContinuityID != "" &&
			res.ContributorAccountContinuityID == viewerContinuity

		authorized := false
		if isPersonalOwner || retainedHistoricalLineage {
			authorized = isOriginalAuthor
		} else if isOriginalAuthor {
			// Original contributor incarnation retains access to all own surviving shared
			// and private items across admissions in the same original lineage.
			authorized = true
		} else if res.Visibility == contract4spaceus.HistoryVisibilityPrivate {
			// Private items are strictly author-only and never counted in summaries.
			return nil, false, nil
		} else if !res.CreatedAt.Before(windowStart) {
			// Exact inclusive 7-day admission window.
			authorized = true
		} else {
			granted, gErr := hasActiveGrantFrom(res.ContributorUID, res.ContributorAccountContinuityID)
			if gErr != nil {
				return nil, false, gErr
			}
			if !granted {
				return nil, true, nil
			}
			authorized = true
		}
		if !authorized {
			return nil, false, nil
		}

		if res.SourceRef == "" {
			return nil, false, contract4spaceus.ErrHistoryStaleAuthority
		}
		srcSnap, srcErr := s.sourceParticipant.ReadSourceVersionInSession(ctx, tx, res.SpaceID, res.LineageID, res.ResourceID, res.SourceRef)
		if srcErr != nil {
			if dalrecord.IsNotFound(srcErr) {
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("%w: %v", contract4spaceus.ErrHistoryStaleAuthority, srcErr)
		}
		if srcSnap.StagingOrUnproven ||
			srcSnap.AmbiguousContinuity ||
			srcSnap.SpaceID != res.SpaceID ||
			srcSnap.LineageID != res.LineageID ||
			srcSnap.ResourceID != res.ResourceID ||
			srcSnap.Kind != res.Kind ||
			srcSnap.OriginalContributorUID != res.ContributorUID ||
			srcSnap.OriginalAccountContinuityID != res.ContributorAccountContinuityID ||
			srcSnap.Visibility != res.Visibility ||
			!persistTimeTrunc(srcSnap.CreatedAt).Equal(res.CreatedAt) ||
			(res.SourceVersion != "" && srcSnap.SourceVersion != res.SourceVersion) {
			return nil, false, contract4spaceus.ErrHistoryStaleAuthority
		}

		return &contract4spaceus.HistoryItemView{
			SpaceID:              res.SpaceID,
			LineageID:            res.LineageID,
			ResourceID:           res.ResourceID,
			Kind:                 res.Kind,
			ContributorUID:       res.ContributorUID,
			ContributorContactID: res.ContributorContactID,
			CreatedAt:            res.CreatedAt,
			Visibility:           res.Visibility,
			SourceRef:            res.SourceRef,
			SourceVersion:        srcSnap.SourceVersion,
			SourcePayload:        srcSnap.Payload,
			AuthorityVersion:     res.AuthorityVersion,
		}, false, nil
	}

	if directMode {
		resKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, targetLineageID, dbo4spaceus.HistoryResourcesCollection, request.ResourceID)
		var res dbo4spaceus.HistoryResourceDbo
		resRec := dalrecord.NewRecordWithData(resKey, &res)
		if err := tx.Get(ctx, resRec); err != nil {
			if dalrecord.IsNotFound(err) {
				return zero, contract4spaceus.ErrHistoryNotFound
			}
			return zero, err
		}
		if !resRec.Exists() {
			return zero, contract4spaceus.ErrHistoryNotFound
		}
		view, _, evalErr := evaluateResource(&res)
		if evalErr != nil {
			return zero, evalErr
		}
		if view == nil {
			return zero, contract4spaceus.ErrHistoryNotFound
		}
		return contract4spaceus.ReadHistoryResult{
			LineageID:      targetLineageID,
			LifecycleEpoch: targetLifecycleEpoch,
			Items:          []contract4spaceus.HistoryItemView{*view},
		}, nil
	}

	pageSize := request.PageSize
	if pageSize == 0 {
		pageSize = contract4spaceus.DefaultHistoryPageSize
	}
	var startAfterOrderKey string
	if request.Cursor != "" {
		cur, cErr := s.decodeCursor(request.Cursor, "history_items", request.SpaceID, targetLineageID, request.ViewerUID, viewerContinuity, viewerAdmission.AdmissionID)
		if cErr != nil {
			return zero, cErr
		}
		startAfterOrderKey = cur.LastOrderKey
	}

	scanCap := pageSize * 4
	if scanCap < 200 {
		scanCap = 200
	}
	scanCap = min(scanCap, maxHistoryScanRecordsPerCall)

	lineageParent := dbo4spaceus.NewHistoryLineageKey(request.SpaceID, targetLineageID)
	var qb dal.IQueryBuilder = dal.From(dal.NewCollectionRef(dbo4spaceus.HistoryResourcesCollection, "", lineageParent)).NewQuery()
	if startAfterOrderKey != "" {
		qb = qb.WhereField("orderKey", dal.GreaterThen, startAfterOrderKey)
	}
	query := qb.OrderBy(dal.AscendingField("orderKey")).
		Limit(scanCap + 1).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(dbo4spaceus.HistoryResourcesCollection, reflect.String, lineageParent),
				&dbo4spaceus.HistoryResourceDbo{},
			)
		})
	recs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, tx)
	if err != nil {
		return zero, err
	}

	hasMoreInStorage := len(recs) > scanCap
	if hasMoreInStorage {
		recs = recs[:scanCap]
	}

	type contribAgg struct {
		total  int
		months map[string]int
	}
	earlierMap := make(map[string]*contribAgg)
	items := make([]contract4spaceus.HistoryItemView, 0, pageSize)
	var lastOrderKey string
	stoppedEarly := false

	for i, r := range recs {
		data := r.Data().(*dbo4spaceus.HistoryResourceDbo)
		view, isEarlierShared, evalErr := evaluateResource(data)
		if evalErr != nil {
			return zero, evalErr
		}
		if view != nil {
			items = append(items, *view)
		} else if isEarlierShared && data.ContributorUID != "" {
			agg := earlierMap[data.ContributorUID]
			if agg == nil {
				agg = &contribAgg{months: make(map[string]int)}
				earlierMap[data.ContributorUID] = agg
			}
			agg.total++
			monthKey := data.CreatedAt.UTC().Format("2006-01")
			agg.months[monthKey]++
		}
		lastOrderKey = data.OrderKey
		if len(items) == pageSize && i < len(recs)-1 {
			stoppedEarly = true
			break
		}
	}

	var nextCursor string
	if (stoppedEarly || hasMoreInStorage) && lastOrderKey != "" {
		nextCursor, err = s.encodeCursor(historyCursorPayload{
			Purpose:             "history_items",
			SpaceID:             request.SpaceID,
			LineageID:           targetLineageID,
			ViewerUID:           request.ViewerUID,
			AccountContinuityID: viewerContinuity,
			AdmissionID:         viewerAdmission.AdmissionID,
			LastOrderKey:        lastOrderKey,
		})
		if err != nil {
			return zero, err
		}
	}

	var summaries []contract4spaceus.EarlierHistorySummary
	if len(earlierMap) > 0 && !isPersonalOwner && !retainedHistoricalLineage {
		contributors := make([]string, 0, len(earlierMap))
		for c := range earlierMap {
			contributors = append(contributors, c)
		}
		sort.Strings(contributors)
		summaries = make([]contract4spaceus.EarlierHistorySummary, 0, len(contributors))
		for _, contributorUID := range contributors {
			agg := earlierMap[contributorUID]
			months := make([]contract4spaceus.EarlierHistoryMonthCount, 0, len(agg.months))
			for m, cnt := range agg.months {
				months = append(months, contract4spaceus.EarlierHistoryMonthCount{Month: m, Count: cnt})
			}
			sort.Slice(months, func(i, j int) bool { return months[i].Month < months[j].Month })

			var hasOpen bool
			var openReqID string
			if subjectKind == contract4spaceus.PrivateMembershipSubjectMember {
				slotID := dbo4spaceus.HistoryPairAdmissionSlotID(contributorUID, request.ViewerUID, viewerAdmission.AdmissionID)
				slotKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, targetLineageID, dbo4spaceus.HistoryOpenRequestSlotsCollection, slotID)
				var slot dbo4spaceus.HistoryOpenRequestSlotDbo
				slotRec := dalrecord.NewRecordWithData(slotKey, &slot)
				sErr := tx.Get(ctx, slotRec)
				if sErr != nil && !dalrecord.IsNotFound(sErr) {
					return zero, sErr
				}
				if sErr == nil && slotRec.Exists() && slot.RequestID != "" {
					rKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, targetLineageID, dbo4spaceus.HistoryRequestsCollection, slot.RequestID)
					var reqDbo dbo4spaceus.HistoryRequestDbo
					rRec := dalrecord.NewRecordWithData(rKey, &reqDbo)
					rErr := tx.Get(ctx, rRec)
					if rErr != nil && !dalrecord.IsNotFound(rErr) {
						return zero, rErr
					}
					if rErr == nil && rRec.Exists() &&
						reqDbo.Status == contract4spaceus.HistoryRequestOpen && now.Before(reqDbo.ExpiresAt) {
						hasOpen = true
						openReqID = reqDbo.RequestID
					}
				}
			}

			summaries = append(summaries, contract4spaceus.EarlierHistorySummary{
				ContributorUID: contributorUID,
				TotalShared:    agg.total,
				Months:         months,
				HasOpenRequest: hasOpen,
				OpenRequestID:  openReqID,
				CanRequest:     subjectKind == contract4spaceus.PrivateMembershipSubjectMember && !hasOpen,
			})
		}
	}

	return contract4spaceus.ReadHistoryResult{
		LineageID:        targetLineageID,
		LifecycleEpoch:   targetLifecycleEpoch,
		Items:            items,
		EarlierSummaries: summaries,
		NextCursor:       nextCursor,
	}, nil
}

func (s *NativeHistoryService) hasHistoricalLineageContinuityInSession(
	ctx context.Context,
	tx dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	lineageID string,
	viewerUID string,
	viewerContinuity string,
) (bool, error) {
	if !contract4spaceus.IsCanonicalAccountContinuityID(viewerContinuity) {
		return false, nil
	}
	lineageParent := dbo4spaceus.NewHistoryLineageKey(spaceID, lineageID)
	admQuery := dal.From(dal.NewCollectionRef(dbo4spaceus.HistoryAdmissionsCollection, "", lineageParent)).
		NewQuery().
		WhereField("viewerUID", dal.Equal, viewerUID).
		Limit(maxHistoryScanRecordsPerCall).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(dbo4spaceus.HistoryAdmissionsCollection, reflect.String, lineageParent),
				&dbo4spaceus.HistoryAdmissionDbo{},
			)
		})
	admRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, admQuery, tx)
	if err != nil {
		return false, err
	}
	for _, ar := range admRecs {
		adm := ar.Data().(*dbo4spaceus.HistoryAdmissionDbo)
		if adm.LineageID == lineageID && adm.ViewerUID == viewerUID && adm.ViewerAccountContinuityID == viewerContinuity {
			return true, nil
		}
	}

	resQuery := dal.From(dal.NewCollectionRef(dbo4spaceus.HistoryResourcesCollection, "", lineageParent)).
		NewQuery().
		WhereField("contributorUID", dal.Equal, viewerUID).
		Limit(maxHistoryScanRecordsPerCall).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(dbo4spaceus.HistoryResourcesCollection, reflect.String, lineageParent),
				&dbo4spaceus.HistoryResourceDbo{},
			)
		})
	resRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, resQuery, tx)
	if err != nil {
		return false, err
	}
	for _, rr := range resRecs {
		res := rr.Data().(*dbo4spaceus.HistoryResourceDbo)
		if res.LineageID == lineageID &&
			res.Status == contract4spaceus.HistoryResourceStatusActive &&
			res.Tombstone == nil &&
			res.ContributorUID == viewerUID &&
			res.ContributorAccountContinuityID == viewerContinuity {
			return true, nil
		}
	}
	return false, nil
}

// ReadHistoryRequests reads bounded contributor Pending Decisions or viewer
// requests in tx, evaluating exact 30-day expiry on-read without sweeps.
func (s *NativeHistoryService) ReadHistoryRequests(
	ctx context.Context,
	tx dal.ReadTransaction,
	query contract4spaceus.ReadHistoryRequestsQuery,
) (contract4spaceus.ReadHistoryRequestsResult, error) {
	var zero contract4spaceus.ReadHistoryRequestsResult
	if s == nil || ctx == nil || isTypedNilReadTransaction(tx) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if coretypes.ValidateSpaceID(query.SpaceID) != nil {
		return zero, fmt.Errorf("%w: invalid spaceID", facade.ErrBadRequest)
	}
	if !validNativeReadTransaction(ctx, tx, query.SpaceID) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if strings.TrimSpace(query.ActorUID) == "" {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if query.Role != contract4spaceus.HistoryRequestRoleContributor && query.Role != contract4spaceus.HistoryRequestRoleViewer {
		return zero, fmt.Errorf("%w: invalid request query role %q", facade.ErrBadRequest, query.Role)
	}
	if query.PageSize < 0 || query.PageSize > contract4spaceus.MaxHistoryPageSize {
		return zero, fmt.Errorf("%w: pageSize must be between 0 and %d", facade.ErrBadRequest, contract4spaceus.MaxHistoryPageSize)
	}
	if isNilHistoryParticipant(s.membershipAuthority) {
		return zero, contract4spaceus.ErrPrivateMembershipUnavailable
	}

	now := s.effectiveNow(query.Now)
	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, query.SpaceID)
	if err != nil {
		return zero, err
	}
	if snap.Status != dbmodels.StatusActive {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	if query.ExpectedLineageID != "" && snap.LineageID != query.ExpectedLineageID {
		return zero, contract4spaceus.ErrSpaceLineageMismatch
	}

	proof, err := s.membershipAuthority.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:           query.SpaceID,
		ExpectedLineageID: snap.LineageID,
		ActorUID:          query.ActorUID,
		SubjectKind:       contract4spaceus.PrivateMembershipSubjectMember,
		RequireLineage:    true,
	})
	if err != nil {
		return zero, err
	}
	adm, err := s.readVerifiedActiveAdmissionInSession(ctx, tx, query.SpaceID, snap.LineageID, proof)
	if err != nil {
		return zero, err
	}
	actorContinuity := proof.AccountContinuityID()

	pageSize := query.PageSize
	if pageSize == 0 {
		pageSize = contract4spaceus.DefaultHistoryPageSize
	}
	var startAfterKey string
	if query.Cursor != "" {
		cur, cErr := s.decodeCursor(query.Cursor, "history_requests:"+string(query.Role), query.SpaceID, snap.LineageID, query.ActorUID, actorContinuity, adm.AdmissionID)
		if cErr != nil {
			return zero, cErr
		}
		startAfterKey = cur.LastOrderKey
	}

	lineageParent := dbo4spaceus.NewHistoryLineageKey(query.SpaceID, snap.LineageID)
	var qb dal.IQueryBuilder = dal.From(dal.NewCollectionRef(dbo4spaceus.HistoryRequestsCollection, "", lineageParent)).NewQuery()
	if startAfterKey != "" {
		qb = qb.WhereField("orderKey", dal.GreaterThen, startAfterKey)
	}
	q := qb.OrderBy(dal.AscendingField("orderKey")).
		Limit(maxHistoryScanRecordsPerCall + 1).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(dbo4spaceus.HistoryRequestsCollection, reflect.String, lineageParent),
				&dbo4spaceus.HistoryRequestDbo{},
			)
		})
	recs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, tx)
	if err != nil {
		return zero, err
	}
	hasMoreInStorage := len(recs) > maxHistoryScanRecordsPerCall
	if hasMoreInStorage {
		recs = recs[:maxHistoryScanRecordsPerCall]
	}

	out := make([]contract4spaceus.HistoryRequest, 0, pageSize)
	var lastOrderKey string
	stoppedEarly := false

	for i, r := range recs {
		data := r.Data().(*dbo4spaceus.HistoryRequestDbo)
		lastOrderKey = data.OrderKey
		if query.Role == contract4spaceus.HistoryRequestRoleContributor {
			if data.ContributorUID != query.ActorUID ||
				(data.ContributorAccountContinuityID != "" && data.ContributorAccountContinuityID != actorContinuity) {
				continue
			}
		} else {
			if data.ViewerUID != query.ActorUID ||
				data.ViewerAdmissionID != adm.AdmissionID ||
				(data.ViewerAccountContinuityID != "" && data.ViewerAccountContinuityID != actorContinuity) {
				continue
			}
		}

		projected := data.ToContract(now)
		// If contributor is reading open Pending Decisions, verify viewer's admission is still active.
		if projected.Status == contract4spaceus.HistoryRequestOpen {
			vAdmKey := dbo4spaceus.NewHistorySubcollectionItemKey(query.SpaceID, snap.LineageID, dbo4spaceus.HistoryAdmissionsCollection, data.ViewerAdmissionID)
			var vAdm dbo4spaceus.HistoryAdmissionDbo
			vAdmRec := dalrecord.NewRecordWithData(vAdmKey, &vAdm)
			vErr := tx.Get(ctx, vAdmRec)
			if vErr != nil && !dalrecord.IsNotFound(vErr) {
				return zero, vErr
			}
			if vErr != nil || !vAdmRec.Exists() || vAdm.Status != contract4spaceus.HistoryAdmissionActive {
				projected.Status = contract4spaceus.HistoryRequestClosedDeparture
			}
		}

		if !query.IncludeResolved && projected.Status != contract4spaceus.HistoryRequestOpen {
			continue
		}
		out = append(out, projected)
		if len(out) == pageSize && i < len(recs)-1 {
			stoppedEarly = true
			break
		}
	}

	var nextCursor string
	if (stoppedEarly || hasMoreInStorage) && lastOrderKey != "" {
		nextCursor, err = s.encodeCursor(historyCursorPayload{
			Purpose:             "history_requests:" + string(query.Role),
			SpaceID:             query.SpaceID,
			LineageID:           snap.LineageID,
			ViewerUID:           query.ActorUID,
			AccountContinuityID: actorContinuity,
			AdmissionID:         adm.AdmissionID,
			LastOrderKey:        lastOrderKey,
		})
		if err != nil {
			return zero, err
		}
	}

	return contract4spaceus.ReadHistoryRequestsResult{
		LineageID:  snap.LineageID,
		Requests:   out,
		NextCursor: nextCursor,
	}, nil
}

// AuthorizeHistoryPublication verifies Space lifecycle epoch, original lineage,
// resource authority, live source/storage generation, and complete audience
// entitlement in the owning dal.ReadwriteTransaction and mints an immutable,
// transaction-bound HistoryPublicationProof.
func (s *NativeHistoryService) AuthorizeHistoryPublication(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.AuthorizeHistoryPublicationRequest,
) (contract4spaceus.HistoryPublicationProof, error) {
	var zero contract4spaceus.HistoryPublicationProof
	if s == nil || ctx == nil || isTypedNilReadTransaction(tx) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if coretypes.ValidateSpaceID(request.SpaceID) != nil {
		return zero, fmt.Errorf("%w: invalid spaceID", facade.ErrBadRequest)
	}
	if !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	claims, err := s.verifyPublicationExpectationsInTransaction(ctx, tx, request)
	if err != nil {
		return zero, err
	}
	return coreProofMinter.SealHistoryPublicationProof(claims)
}

// VerifyHistoryPublicationInTransaction re-verifies a Core-minted
// HistoryPublicationProof inside its exact owning ReadwriteTransaction so a
// previously minted proof can never be reused across transactions or after an
// intervening revocation, visibility change, departure, or source mutation.
func (s *NativeHistoryService) VerifyHistoryPublicationInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	proof contract4spaceus.HistoryPublicationProof,
	now time.Time,
) error {
	if s == nil || ctx == nil || isTypedNilReadTransaction(tx) {
		return contract4spaceus.ErrHistoryUnauthorized
	}
	if err := proof.ValidateForTransaction(tx); err != nil {
		return err
	}
	if !validNativeWriteTransaction(ctx, tx, proof.SpaceID()) {
		return contract4spaceus.ErrHistoryUnauthorized
	}
	claims := proof.Claims()
	expectations := make([]contract4spaceus.HistoryPublicationResourceExpectation, 0, len(claims.Resources))
	for _, rb := range claims.Resources {
		expectations = append(expectations, contract4spaceus.HistoryPublicationResourceExpectation{
			ResourceID:               rb.ResourceID,
			ExpectedSourceRef:        rb.SourceRef,
			ExpectedSourceVersion:    rb.SourceVersion,
			ExpectedStorageGen:       rb.StorageGeneration,
			ExpectedAuthorityVersion: rb.AuthorityVersion,
		})
	}
	reverified, err := s.verifyPublicationExpectationsInTransaction(ctx, tx, contract4spaceus.AuthorizeHistoryPublicationRequest{
		SpaceID:                claims.SpaceID,
		ExpectedLineageID:      claims.LineageID,
		ExpectedLifecycleEpoch: claims.LifecycleEpoch,
		AudienceMode:           claims.AudienceMode,
		RecipientUIDs:          claims.RecipientUIDs,
		Resources:              expectations,
		Now:                    now,
	})
	if err != nil {
		return err
	}
	if reverified.AudienceDigest != proof.AudienceDigest() {
		return fmt.Errorf("%w: publication audience admission digest changed", contract4spaceus.ErrHistoryStaleAuthority)
	}
	return nil
}

func (s *NativeHistoryService) verifyPublicationExpectationsInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.AuthorizeHistoryPublicationRequest,
) (contract4spaceus.HistoryPublicationProofClaims, error) {
	var zero contract4spaceus.HistoryPublicationProofClaims
	if !contract4spaceus.IsCanonicalSpaceLineageID(request.ExpectedLineageID) {
		return zero, contract4spaceus.ErrSpaceLineageUnavailable
	}
	if err := dbo4spaceus.ValidateSpaceLifecycleEpoch(request.ExpectedLifecycleEpoch); err != nil {
		return zero, fmt.Errorf("%w: expectedLifecycleEpoch is required for publication authorization", facade.ErrBadRequest)
	}
	if len(request.Resources) == 0 || len(request.Resources) > contract4spaceus.MaxPublicationResourcesPerCheck {
		return zero, fmt.Errorf("%w: resources count must be between 1 and %d",
			facade.ErrBadRequest, contract4spaceus.MaxPublicationResourcesPerCheck)
	}
	for _, exp := range request.Resources {
		if err := exp.Validate(); err != nil {
			return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
		}
	}
	switch request.AudienceMode {
	case contract4spaceus.HistoryPublicationAudienceBroadSpace:
		if len(request.RecipientUIDs) > 0 {
			return zero, fmt.Errorf("%w: broad_space audience cannot specify recipientUIDs", facade.ErrBadRequest)
		}
	case contract4spaceus.HistoryPublicationAudienceExplicitRecipients:
		if len(request.RecipientUIDs) == 0 {
			return zero, fmt.Errorf("%w: explicit_recipients audience requires at least one recipientUID", facade.ErrBadRequest)
		}
	default:
		return zero, fmt.Errorf("%w: invalid audienceMode %q", facade.ErrBadRequest, request.AudienceMode)
	}
	if isNilHistoryParticipant(s.sourceParticipant) {
		return zero, fmt.Errorf("%w: source participant is required for publication authorization", contract4spaceus.ErrHistoryStaleAuthority)
	}

	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if err != nil {
		return zero, err
	}
	if snap.Status != dbmodels.StatusActive {
		return zero, contract4spaceus.ErrHistoryStaleAuthority
	}
	if snap.LineageID != request.ExpectedLineageID {
		return zero, contract4spaceus.ErrSpaceLineageMismatch
	}
	if snap.LifecycleEpoch != request.ExpectedLifecycleEpoch {
		return zero, contract4spaceus.ErrHistoryStaleAuthority
	}

	// Verify lineage anchor exists in tx so recreated Spaces cannot restamp unanchored data.
	anchorKey := dbo4spaceus.NewHistoryLineageKey(request.SpaceID, snap.LineageID)
	var anchor dbo4spaceus.HistoryLineageDbo
	anchorRec := dalrecord.NewRecordWithData(anchorKey, &anchor)
	if aErr := tx.Get(ctx, anchorRec); aErr != nil {
		if dalrecord.IsNotFound(aErr) {
			return zero, contract4spaceus.ErrSpaceLineageUnavailable
		}
		return zero, aErr
	}
	if !anchorRec.Exists() || anchor.Validate() != nil || anchor.LineageID != snap.LineageID {
		return zero, contract4spaceus.ErrSpaceLineageUnavailable
	}

	loadedResources := make([]dbo4spaceus.HistoryResourceDbo, 0, len(request.Resources))
	bindings := make([]contract4spaceus.HistoryPublicationResourceBinding, 0, len(request.Resources))
	seenRes := make(map[string]bool, len(request.Resources))

	for _, exp := range request.Resources {
		if err := dbo4spaceus.ValidateHistoryDocToken("resourceID", exp.ResourceID); err != nil {
			return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
		}
		if seenRes[exp.ResourceID] {
			return zero, fmt.Errorf("%w: duplicate resourceID %q", facade.ErrBadRequest, exp.ResourceID)
		}
		seenRes[exp.ResourceID] = true

		resKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryResourcesCollection, exp.ResourceID)
		var res dbo4spaceus.HistoryResourceDbo
		resRec := dalrecord.NewRecordWithData(resKey, &res)
		if err := tx.Get(ctx, resRec); err != nil {
			if dalrecord.IsNotFound(err) {
				return zero, contract4spaceus.ErrHistoryNotFound
			}
			return zero, err
		}
		if !resRec.Exists() || res.LineageID != snap.LineageID {
			return zero, contract4spaceus.ErrHistoryNotFound
		}
		if res.Status != contract4spaceus.HistoryResourceStatusActive || res.Tombstone != nil {
			return zero, contract4spaceus.ErrHistoryStaleAuthority
		}
		if res.SourceRef != exp.ExpectedSourceRef ||
			res.SourceVersion != exp.ExpectedSourceVersion ||
			res.AuthorityVersion != exp.ExpectedAuthorityVersion {
			return zero, contract4spaceus.ErrHistoryStaleAuthority
		}

		srcSnap, srcErr := s.sourceParticipant.ReadSourceVersionInSession(ctx, tx, request.SpaceID, snap.LineageID, res.ResourceID, res.SourceRef)
		if srcErr != nil {
			return zero, fmt.Errorf("%w: %v", contract4spaceus.ErrHistoryStaleAuthority, srcErr)
		}
		if srcSnap.StagingOrUnproven ||
			srcSnap.AmbiguousContinuity ||
			srcSnap.SpaceID != request.SpaceID ||
			srcSnap.LineageID != snap.LineageID ||
			srcSnap.ResourceID != res.ResourceID ||
			srcSnap.Kind != res.Kind ||
			srcSnap.OriginalContributorUID != res.ContributorUID ||
			srcSnap.OriginalAccountContinuityID != res.ContributorAccountContinuityID ||
			srcSnap.Visibility != res.Visibility ||
			!persistTimeTrunc(srcSnap.CreatedAt).Equal(res.CreatedAt) ||
			srcSnap.SourceRef != res.SourceRef ||
			srcSnap.SourceVersion != res.SourceVersion ||
			srcSnap.StorageGeneration != exp.ExpectedStorageGen {
			return zero, contract4spaceus.ErrHistoryStaleAuthority
		}

		loadedResources = append(loadedResources, res)
		bindings = append(bindings, contract4spaceus.HistoryPublicationResourceBinding{
			ResourceID:        res.ResourceID,
			SourceRef:         res.SourceRef,
			SourceVersion:     srcSnap.SourceVersion,
			StorageGeneration: srcSnap.StorageGeneration,
			AuthorityVersion:  res.AuthorityVersion,
		})
	}

	var audienceDigest string
	var normalizedRecipients []string
	switch request.AudienceMode {
	case contract4spaceus.HistoryPublicationAudienceBroadSpace:
		audienceDigest = dbo4spaceus.HistorySlotDigest("broad-space", string(request.SpaceID), snap.LineageID, snap.LifecycleEpoch)
		// Broad Space-wide projections cannot carry private or admission-window/grant-restricted
		// group history items because new or revoked members would read unfiltered output.
		for _, res := range loadedResources {
			if res.Visibility != contract4spaceus.HistoryVisibilityShared {
				return zero, contract4spaceus.ErrHistoryForbidden
			}
			policy, pErr := s.policyForKind(res.Kind)
			if pErr != nil || policy.NewMemberHistoryWindow > 0 || snap.InviteGate != "" {
				return zero, fmt.Errorf("%w: window- or membership-scoped history cannot be published to an unfiltered broad Space projection",
					contract4spaceus.ErrHistoryForbidden)
			}
		}

	case contract4spaceus.HistoryPublicationAudienceExplicitRecipients:
		normalizedRecipients = slices.Clone(request.RecipientUIDs)
		sort.Strings(normalizedRecipients)
		normalizedRecipients = slices.Compact(normalizedRecipients)

		digestParts := []string{"explicit-recipients", string(request.SpaceID), snap.LineageID, snap.LifecycleEpoch}
		for _, uid := range normalizedRecipients {
			if err := dbo4spaceus.ValidateHistoryDocToken("recipientUID", uid); err != nil {
				return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
			}
			if snap.SpaceType == coretypes.SpaceTypePersonal && snap.InviteGate == "" {
				_, ownerContinuity, pErr := s.verifyPersonalOwnerWithContinuityInSession(ctx, tx, uid, request.SpaceID, snap.LineageID, false)
				if pErr != nil {
					return zero, contract4spaceus.ErrHistoryForbidden
				}
				for _, res := range loadedResources {
					if res.ContributorUID != uid || res.ContributorAccountContinuityID != ownerContinuity {
						return zero, contract4spaceus.ErrHistoryForbidden
					}
				}
				digestParts = append(digestParts, uid+":"+ownerContinuity+":personal_owner")
				continue
			}

			if isNilHistoryParticipant(s.membershipAuthority) {
				return zero, contract4spaceus.ErrPrivateMembershipUnavailable
			}
			proof, pErr := s.membershipAuthority.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
				SpaceID:           request.SpaceID,
				ExpectedLineageID: snap.LineageID,
				ActorUID:          uid,
				SubjectKind:       contract4spaceus.PrivateMembershipSubjectMember,
				RequireLineage:    true,
			})
			if pErr != nil {
				return zero, contract4spaceus.ErrHistoryForbidden
			}
			adm, aErr := s.readVerifiedActiveAdmissionInSession(ctx, tx, request.SpaceID, snap.LineageID, proof)
			if aErr != nil {
				return zero, contract4spaceus.ErrHistoryForbidden
			}
			recipientContinuity := proof.AccountContinuityID()
			for _, res := range loadedResources {
				if res.ContributorUID == uid && res.ContributorAccountContinuityID == recipientContinuity {
					continue
				}
				if res.Visibility == contract4spaceus.HistoryVisibilityPrivate {
					return zero, contract4spaceus.ErrHistoryForbidden
				}
				policy, polErr := s.policyForKind(res.Kind)
				if polErr != nil {
					return zero, polErr
				}
				windowStart := adm.AdmittedAt.Add(-policy.NewMemberHistoryWindow)
				if res.CreatedAt.Before(windowStart) {
					slotID := dbo4spaceus.HistoryPairAdmissionSlotID(res.ContributorUID, uid, adm.AdmissionID)
					grantKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryGrantsCollection, slotID)
					var g dbo4spaceus.HistoryGrantDbo
					gRec := dalrecord.NewRecordWithData(grantKey, &g)
					gErr := tx.Get(ctx, gRec)
					if gErr != nil && !dalrecord.IsNotFound(gErr) {
						return zero, gErr
					}
					if gErr != nil || !gRec.Exists() ||
						g.Status != contract4spaceus.HistoryGrantActive ||
						g.ContributorAccountContinuityID != res.ContributorAccountContinuityID ||
						g.ViewerAccountContinuityID != recipientContinuity {
						return zero, contract4spaceus.ErrHistoryForbidden
					}
				}
			}
			digestParts = append(digestParts, uid+":"+recipientContinuity+":"+adm.AdmissionID)
		}
		audienceDigest = dbo4spaceus.HistorySlotDigest(digestParts...)
	}

	issuedAt := persistTimeTrunc(s.effectiveNow(request.Now))
	return contract4spaceus.HistoryPublicationProofClaims{
		SpaceID:           request.SpaceID,
		LineageID:         snap.LineageID,
		LifecycleEpoch:    snap.LifecycleEpoch,
		AudienceMode:      request.AudienceMode,
		AudienceDigest:    audienceDigest,
		RecipientUIDs:     normalizedRecipients,
		Resources:         bindings,
		IssuedAt:          issuedAt,
		OwningTransaction: tx,
	}, nil
}

// DeleteHistoryResource writes an irreversible owner tombstone and coordinates
// bounded source/derived-copy cleanup in the same ReadwriteTransaction.
func (s *NativeHistoryService) DeleteHistoryResource(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.DeleteHistoryResourceRequest,
) (contract4spaceus.DeleteHistoryResourceResult, error) {
	var zero contract4spaceus.DeleteHistoryResourceResult
	if s == nil || !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("resourceID", request.ResourceID); err != nil {
		return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if strings.TrimSpace(request.ActorUID) == "" {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	batchLimit, err := normalizeCleanupBatchLimit(request.CleanupBatchLimit)
	if err != nil {
		return zero, err
	}

	// Phase 1: Reads ONLY.
	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if err != nil {
		return zero, err
	}
	if snap.Status != dbmodels.StatusActive {
		return zero, contract4spaceus.ErrHistoryInvalidState
	}
	if request.ExpectedLineageID != "" && snap.LineageID != request.ExpectedLineageID {
		return zero, contract4spaceus.ErrSpaceLineageMismatch
	}

	var actorContinuity string
	if (snap.SpaceType == coretypes.SpaceTypePersonal && snap.InviteGate == "") || request.Mode == contract4spaceus.HistoryReadModePersonalOwner {
		if _, actorContinuity, err = s.verifyPersonalOwnerWithContinuityInSession(ctx, tx, request.ActorUID, request.SpaceID, snap.LineageID, false); err != nil {
			return zero, err
		}
	} else {
		if isNilHistoryParticipant(s.membershipAuthority) {
			return zero, contract4spaceus.ErrPrivateMembershipUnavailable
		}
		proof, pErr := s.membershipAuthority.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
			SpaceID:           request.SpaceID,
			ExpectedLineageID: snap.LineageID,
			ActorUID:          request.ActorUID,
			SubjectKind:       contract4spaceus.PrivateMembershipSubjectMember,
			RequireLineage:    true,
		})
		if pErr != nil {
			return zero, pErr
		}
		if _, aErr := s.readVerifiedActiveAdmissionInSession(ctx, tx, request.SpaceID, snap.LineageID, proof); aErr != nil {
			return zero, aErr
		}
		actorContinuity = proof.AccountContinuityID()
	}

	resKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryResourcesCollection, request.ResourceID)
	var res dbo4spaceus.HistoryResourceDbo
	resRec := dalrecord.NewRecordWithData(resKey, &res)
	if err := tx.Get(ctx, resRec); err != nil {
		if dalrecord.IsNotFound(err) {
			return zero, contract4spaceus.ErrHistoryNotFound
		}
		return zero, err
	}
	if !resRec.Exists() || res.LineageID != snap.LineageID || res.Status == contract4spaceus.HistoryResourceStatusQuarantined {
		return zero, contract4spaceus.ErrHistoryNotFound
	}

	cleanupID := dbo4spaceus.HistoryResourceCleanupID(request.ResourceID)
	cleanupKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryCleanupsCollection, cleanupID)
	var cleanup dbo4spaceus.HistoryCleanupDbo
	cleanupRec := dalrecord.NewRecordWithData(cleanupKey, &cleanup)
	cleanupErr := tx.Get(ctx, cleanupRec)
	if cleanupErr != nil && !dalrecord.IsNotFound(cleanupErr) {
		return zero, cleanupErr
	}

	var origSourceRef, origSourceVer, origContribUID, origContribContinuity string
	var origKind contract4spaceus.HistoryResourceKind

	alreadyTombstoned := res.Status == contract4spaceus.HistoryResourceStatusTombstoned && res.Tombstone != nil
	if alreadyTombstoned {
		if cleanupErr != nil || !cleanupRec.Exists() ||
			cleanup.OriginalContributorUID != request.ActorUID ||
			(cleanup.OriginalAccountContinuity != "" && cleanup.OriginalAccountContinuity != actorContinuity) {
			return zero, contract4spaceus.ErrHistoryNotFound
		}
		if cleanup.Status == dbo4spaceus.HistoryCleanupCompleted {
			return contract4spaceus.DeleteHistoryResourceResult{
				ResourceID:            request.ResourceID,
				Tombstoned:            true,
				CleanupComplete:       true,
				RemainingCleanupCount: 0,
				AuthorityVersion:      res.AuthorityVersion,
			}, nil
		}
		origSourceRef = cleanup.OriginalSourceRef
		origSourceVer = cleanup.OriginalSourceVersion
		origKind = cleanup.OriginalKind
		if origKind == "" {
			origKind = res.Kind
		}
		origContribUID = cleanup.OriginalContributorUID
		origContribContinuity = cleanup.OriginalAccountContinuity
	} else {
		if res.ContributorUID != request.ActorUID || res.ContributorAccountContinuityID != actorContinuity {
			return zero, contract4spaceus.ErrHistoryForbidden
		}
		if request.ExpectedAuthorityVersion > 0 && res.AuthorityVersion != request.ExpectedAuthorityVersion {
			return zero, contract4spaceus.ErrHistoryConflict
		}
		if request.ExpectedSourceVersion != "" && res.SourceVersion != request.ExpectedSourceVersion {
			return zero, contract4spaceus.ErrHistoryConflict
		}
		origSourceRef = res.SourceRef
		origSourceVer = res.SourceVersion
		origKind = res.Kind
		origContribUID = res.ContributorUID
		origContribContinuity = res.ContributorAccountContinuityID
	}

	if isNilHistoryParticipant(s.sourceParticipant) {
		return zero, contract4spaceus.ErrHistoryErasureIncomplete
	}

	targetContract := res.ToContract()
	targetContract.Kind = origKind
	targetContract.ContributorUID = origContribUID
	targetContract.ContributorAccountContinuityID = origContribContinuity
	targetContract.SourceRef = origSourceRef
	targetContract.SourceVersion = origSourceVer

	contentMut, err := s.sourceParticipant.PrepareDeleteResourceContentInTransaction(ctx, tx, request.SpaceID, snap.LineageID, targetContract, batchLimit)
	if err != nil {
		return zero, err
	}
	if isNilHistoryParticipant(contentMut) || contentMut.RemainingCopies() < 0 {
		return zero, contract4spaceus.ErrHistoryErasureIncomplete
	}
	remaining := contentMut.RemainingCopies()

	// Phase 2: Writes ONLY.
	nowTrunc := persistTimeTrunc(s.effectiveNow(request.Now))
	if !alreadyTombstoned {
		res.Status = contract4spaceus.HistoryResourceStatusTombstoned
		res.Tombstone = &contract4spaceus.HistoryTombstone{
			Kind:      contract4spaceus.HistoryTombstoneDeleted,
			DeletedAt: nowTrunc,
		}
		// Clear contributor and source fields on the tombstone so owner-deleted items
		// are never re-matched or turned into visible placeholders by later contributor erasure.
		res.ContributorUID = ""
		res.ContributorAccountContinuityID = ""
		res.ContributorContactID = ""
		res.SourceRef = ""
		res.SourceVersion = ""
		res.UpdatedAt = nowTrunc
		res.AuthorityVersion++
		if err := res.Validate(); err != nil {
			return zero, err
		}
		if err := tx.Set(ctx, resRec); err != nil {
			return zero, err
		}
	}

	if err := contentMut.Apply(ctx, tx); err != nil {
		return zero, err
	}

	nextCleanupVer := 1
	if cleanupErr == nil && cleanupRec.Exists() {
		nextCleanupVer = cleanup.Version + 1
	}
	newCleanup := &dbo4spaceus.HistoryCleanupDbo{
		CleanupID:                 cleanupID,
		Kind:                      "delete_resource",
		SpaceID:                   request.SpaceID,
		LineageID:                 snap.LineageID,
		TargetResourceID:          request.ResourceID,
		OriginalContributorUID:    origContribUID,
		OriginalAccountContinuity: origContribContinuity,
		Status:                    dbo4spaceus.HistoryCleanupCompleted,
		RemainingCleanupCount:     remaining,
		UpdatedAt:                 nowTrunc,
		Version:                   nextCleanupVer,
	}
	if remaining > 0 {
		newCleanup.Status = dbo4spaceus.HistoryCleanupPending
		newCleanup.OriginalSourceRef = origSourceRef
		newCleanup.OriginalSourceVersion = origSourceVer
		newCleanup.OriginalKind = origKind
	} else {
		newCleanup.CompletedAt = &nowTrunc
	}
	if err := tx.Set(ctx, dalrecord.NewRecordWithData(cleanupKey, newCleanup)); err != nil {
		return zero, err
	}

	return contract4spaceus.DeleteHistoryResourceResult{
		ResourceID:            request.ResourceID,
		Tombstoned:            true,
		CleanupComplete:       remaining == 0,
		RemainingCleanupCount: remaining,
		AuthorityVersion:      res.AuthorityVersion,
	}, nil
}

// EraseHistoryContributor performs bounded contributor erasure across native
// resources, comments, saved summary lines, grants, open requests, admission,
// and derived copies. Complete is never true while required copies remain.
func (s *NativeHistoryService) EraseHistoryContributor(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.EraseHistoryContributorRequest,
) (contract4spaceus.EraseHistoryContributorResult, error) {
	var zero contract4spaceus.EraseHistoryContributorResult
	if s == nil || !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("contributorUID", request.ContributorUID); err != nil {
		return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if strings.TrimSpace(request.ActorUID) == "" {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	batchLimit, err := normalizeCleanupBatchLimit(request.BatchLimit)
	if err != nil {
		return zero, err
	}

	// Phase 1: Reads ONLY.
	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if err != nil {
		return zero, err
	}
	if request.ExpectedLineageID != "" && snap.LineageID != request.ExpectedLineageID {
		return zero, contract4spaceus.ErrSpaceLineageMismatch
	}

	// Authorize self-erasure (even after contributor has departed the group or Space is archived)
	// or verified native system principal.
	var targetContinuity string
	if request.SystemPrincipal != nil {
		expectedSpace := snap.ParentSpaceID
		if expectedSpace == "" {
			expectedSpace = snap.SpaceID
		}
		if snap.InviteGate == "" ||
			request.SystemPrincipal.SpaceID != expectedSpace ||
			request.SystemPrincipal.Gate != snap.InviteGate ||
			request.SystemPrincipal.ExpectedUserID != request.ActorUID {
			return zero, contract4spaceus.ErrHistoryForbidden
		}
		if err := VerifySystemPrincipalInTransaction(ctx, tx, *request.SystemPrincipal); err != nil {
			return zero, err
		}
		if !contract4spaceus.IsCanonicalAccountContinuityID(request.TargetAccountContinuityID) || dbo4spaceus.ValidateHistoryDocToken("targetAdmissionID", request.TargetAdmissionID) != nil {
			return zero, contract4spaceus.ErrHistoryForbidden
		}
		var targetAdmission dbo4spaceus.HistoryAdmissionDbo
		targetRec := dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryAdmissionsCollection, request.TargetAdmissionID), &targetAdmission)
		if targetErr := tx.Get(ctx, targetRec); targetErr != nil {
			return zero, targetErr
		}
		if !targetRec.Exists() || targetAdmission.SpaceID != request.SpaceID || targetAdmission.LineageID != snap.LineageID || targetAdmission.AdmissionID != request.TargetAdmissionID || targetAdmission.ViewerUID != request.ContributorUID || targetAdmission.ViewerAccountContinuityID != request.TargetAccountContinuityID {
			return zero, contract4spaceus.ErrHistoryForbidden
		}
		targetContinuity = request.TargetAccountContinuityID

	} else {
		if request.ActorUID != request.ContributorUID {
			return zero, contract4spaceus.ErrHistoryForbidden
		}
		actorUser, aErr := s.readActiveUserInSession(ctx, tx, request.ActorUID)
		if aErr != nil {
			return zero, aErr
		}
		targetContinuity = actorUser.Data.AccountContinuityID
		if request.TargetAccountContinuityID != "" && request.TargetAccountContinuityID != targetContinuity {
			return zero, contract4spaceus.ErrHistoryForbidden
		}
		if request.TargetAdmissionID != "" {
			if dbo4spaceus.ValidateHistoryDocToken("targetAdmissionID", request.TargetAdmissionID) != nil {
				return zero, contract4spaceus.ErrHistoryForbidden
			}
			var targetAdmission dbo4spaceus.HistoryAdmissionDbo
			targetRec := dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryAdmissionsCollection, request.TargetAdmissionID), &targetAdmission)
			if targetErr := tx.Get(ctx, targetRec); targetErr != nil {
				return zero, targetErr
			}
			if !targetRec.Exists() || targetAdmission.SpaceID != request.SpaceID || targetAdmission.LineageID != snap.LineageID || targetAdmission.ViewerUID != request.ContributorUID || targetAdmission.ViewerAccountContinuityID != targetContinuity || targetAdmission.AdmissionID != request.TargetAdmissionID {
				return zero, contract4spaceus.ErrHistoryForbidden
			}
		}

	}

	if isNilHistoryParticipant(s.sourceParticipant) {
		return zero, contract4spaceus.ErrHistoryErasureIncomplete
	}

	lineageParent := dbo4spaceus.NewHistoryLineageKey(request.SpaceID, snap.LineageID)

	cleanupID := dbo4spaceus.HistoryContributorErasureCleanupID(request.ContributorUID, targetContinuity)
	cleanupKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryCleanupsCollection, cleanupID)
	var existingCleanup dbo4spaceus.HistoryCleanupDbo
	cleanupRec := dalrecord.NewRecordWithData(cleanupKey, &existingCleanup)
	cleanupErr := tx.Get(ctx, cleanupRec)
	if cleanupErr != nil && !dalrecord.IsNotFound(cleanupErr) {
		return zero, cleanupErr
	}

	// 1. Bounded query of untombstoned contributor resources (tombstoning clears contributorUID).
	resQuery := dal.From(dal.NewCollectionRef(dbo4spaceus.HistoryResourcesCollection, "", lineageParent)).
		NewQuery().
		WhereField("contributorUID", dal.Equal, request.ContributorUID).
		WhereField("contributorAccountContinuityId", dal.Equal, targetContinuity).
		Limit(batchLimit + 1).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(dbo4spaceus.HistoryResourcesCollection, reflect.String, lineageParent),
				&dbo4spaceus.HistoryResourceDbo{},
			)
		})
	resRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, resQuery, tx)
	if err != nil {
		return zero, err
	}
	moreResources := len(resRecs) > batchLimit
	if moreResources {
		resRecs = resRecs[:batchLimit]
	}

	// 2. Active admission of contributor (if still admitted).
	ptrKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryActiveAdmissionsCollection, request.ContributorUID)
	var activePtr dbo4spaceus.HistoryActiveAdmissionDbo
	ptrRec := dalrecord.NewRecordWithData(ptrKey, &activePtr)
	ptrErr := tx.Get(ctx, ptrRec)
	if ptrErr != nil && !dalrecord.IsNotFound(ptrErr) {
		return zero, ptrErr
	}
	var activeAdmRec dalrecord.Record
	var activeAdm dbo4spaceus.HistoryAdmissionDbo
	deleteActivePtr := false
	if ptrErr == nil && ptrRec.Exists() && activePtr.AdmissionID != "" {
		if activePtr.ViewerAccountContinuityID == targetContinuity {
			deleteActivePtr = true
			admKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryAdmissionsCollection, activePtr.AdmissionID)
			activeAdmRec = dalrecord.NewRecordWithData(admKey, &activeAdm)
			if aErr := tx.Get(ctx, activeAdmRec); aErr != nil && !dalrecord.IsNotFound(aErr) {
				return zero, aErr
			}
			if activeAdmRec.Exists() && (activeAdm.SpaceID != request.SpaceID || activeAdm.LineageID != snap.LineageID || activeAdm.ViewerUID != request.ContributorUID || activeAdm.ViewerAccountContinuityID != targetContinuity || activeAdm.AdmissionID != activePtr.AdmissionID) {
				return zero, contract4spaceus.ErrHistoryStaleAuthority
			}

		}
	}

	// 3. Cursor-resumed single-field ascending scan of grants so large histories
	// (>400 revoked grants) advance strictly forward without false early completion.
	var grantCursor string
	grantsExhausted := false
	var reqCursor string
	requestsExhausted := false
	if cleanupErr == nil && cleanupRec.Exists() && (existingCleanup.OriginalAccountContinuity != targetContinuity || existingCleanup.TargetContributorUID != request.ContributorUID || existingCleanup.SpaceID != request.SpaceID || existingCleanup.LineageID != snap.LineageID) {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	if cleanupErr == nil && cleanupRec.Exists() && existingCleanup.Status == dbo4spaceus.HistoryCleanupPending {
		grantCursor = existingCleanup.GrantScanCursor
		grantsExhausted = existingCleanup.GrantsExhausted
		reqCursor = existingCleanup.RequestScanCursor
		requestsExhausted = existingCleanup.RequestsExhausted
	}

	nextGrantCursor := grantCursor
	var grantsToRevoke []*dbo4spaceus.HistoryGrantDbo
	if !grantsExhausted {
		var gqb dal.IQueryBuilder = dal.From(dal.NewCollectionRef(dbo4spaceus.HistoryGrantsCollection, "", lineageParent)).NewQuery()
		if grantCursor != "" {
			gqb = gqb.WhereField("scanKey", dal.GreaterThen, grantCursor)
		}
		gq := gqb.OrderBy(dal.AscendingField("scanKey")).
			Limit(maxHistoryScanRecordsPerCall + 1).
			SelectIntoRecord(func() dalrecord.Record {
				return dalrecord.NewRecordWithData(
					dalrecord.NewIncompleteKey(dbo4spaceus.HistoryGrantsCollection, reflect.String, lineageParent),
					&dbo4spaceus.HistoryGrantDbo{},
				)
			})
		grantPage, gErr := dal.ExecuteQueryAndReadAllToRecords(ctx, gq, tx)
		if gErr != nil {
			return zero, gErr
		}
		stoppedAtBatchCap := false
		limit := len(grantPage)
		if limit > maxHistoryScanRecordsPerCall {
			limit = maxHistoryScanRecordsPerCall
		}
		for i := 0; i < limit; i++ {
			g := grantPage[i].Data().(*dbo4spaceus.HistoryGrantDbo)
			scanKey := g.ScanKey
			if scanKey == "" {
				scanKey = g.GrantID
			}
			matchesContributor := (g.ContributorUID == request.ContributorUID &&
				g.ContributorAccountContinuityID == targetContinuity) ||
				(g.ViewerUID == request.ContributorUID &&
					g.ViewerAccountContinuityID == targetContinuity)
			if matchesContributor && g.Status == contract4spaceus.HistoryGrantActive {
				if len(grantsToRevoke) >= batchLimit {
					stoppedAtBatchCap = true
					break
				}
				copied := *g
				if copied.ScanKey == "" {
					copied.ScanKey = copied.GrantID
				}
				grantsToRevoke = append(grantsToRevoke, &copied)
			}
			nextGrantCursor = scanKey
		}
		grantsExhausted = !stoppedAtBatchCap && len(grantPage) <= maxHistoryScanRecordsPerCall
	}

	// 4. Cursor-resumed single-field ascending scan of requests on orderKey.
	nextReqCursor := reqCursor
	var reqsToClose []*dbo4spaceus.HistoryRequestDbo
	if !requestsExhausted {
		var rqb dal.IQueryBuilder = dal.From(dal.NewCollectionRef(dbo4spaceus.HistoryRequestsCollection, "", lineageParent)).NewQuery()
		if reqCursor != "" {
			rqb = rqb.WhereField("orderKey", dal.GreaterThen, reqCursor)
		}
		rq := rqb.OrderBy(dal.AscendingField("orderKey")).
			Limit(maxHistoryScanRecordsPerCall + 1).
			SelectIntoRecord(func() dalrecord.Record {
				return dalrecord.NewRecordWithData(
					dalrecord.NewIncompleteKey(dbo4spaceus.HistoryRequestsCollection, reflect.String, lineageParent),
					&dbo4spaceus.HistoryRequestDbo{},
				)
			})
		reqPage, rErr := dal.ExecuteQueryAndReadAllToRecords(ctx, rq, tx)
		if rErr != nil {
			return zero, rErr
		}
		stoppedAtBatchCap := false
		limit := len(reqPage)
		if limit > maxHistoryScanRecordsPerCall {
			limit = maxHistoryScanRecordsPerCall
		}
		for i := 0; i < limit; i++ {
			r := reqPage[i].Data().(*dbo4spaceus.HistoryRequestDbo)
			matchesContributor := (r.ContributorUID == request.ContributorUID &&
				r.ContributorAccountContinuityID == targetContinuity) ||
				(r.ViewerUID == request.ContributorUID &&
					r.ViewerAccountContinuityID == targetContinuity)
			if matchesContributor && r.Status == contract4spaceus.HistoryRequestOpen {
				if len(reqsToClose) >= batchLimit {
					stoppedAtBatchCap = true
					break
				}
				copied := *r
				reqsToClose = append(reqsToClose, &copied)
			}
			nextReqCursor = r.OrderKey
		}
		requestsExhausted = !stoppedAtBatchCap && len(reqPage) <= maxHistoryScanRecordsPerCall
	}

	var slotsToDelete []*dalrecord.Key
	for _, r := range reqsToClose {
		slotID := dbo4spaceus.HistoryPairAdmissionSlotID(r.ContributorUID, r.ViewerUID, r.ViewerAdmissionID)
		slotKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryOpenRequestSlotsCollection, slotID)
		var slot dbo4spaceus.HistoryOpenRequestSlotDbo
		slotRec := dalrecord.NewRecordWithData(slotKey, &slot)
		sErr := tx.Get(ctx, slotRec)
		if sErr != nil && !dalrecord.IsNotFound(sErr) {
			return zero, sErr
		}
		if sErr == nil && slotRec.Exists() && slot.RequestID == r.RequestID {
			slotsToDelete = append(slotsToDelete, slotKey)
		}
	}

	nowTrunc := persistTimeTrunc(s.effectiveNow(request.Now))

	// 5. Prepare source, comment, summary-line, and derived-copy erasure BEFORE writes.
	contentMut, err := s.sourceParticipant.PrepareEraseContributorContentInTransaction(ctx, tx, request.SpaceID, snap.LineageID, contract4spaceus.HistoryContributorErasureTarget{ContributorUID: request.ContributorUID, AccountContinuityID: targetContinuity}, batchLimit)
	if err != nil {
		return zero, err
	}
	if isNilHistoryParticipant(contentMut) || contentMut.RemainingCopies() < 0 {
		return zero, contract4spaceus.ErrHistoryErasureIncomplete
	}
	remainingSourceCopies := contentMut.RemainingCopies()

	var scrubbedResourcesToUpdate []dalrecord.Record
	if verUpdater, ok := contentMut.(contract4spaceus.PreparedHistoryResourceVersionUpdates); ok {
		verMap := verUpdater.UpdatedResourceSourceVersions()
		if len(verMap) > 0 {
			scrubIDs := make([]string, 0, len(verMap))
			for id := range verMap {
				scrubIDs = append(scrubIDs, id)
			}
			sort.Strings(scrubIDs)
			for _, id := range scrubIDs {
				newVer := strings.TrimSpace(verMap[id])
				if newVer == "" {
					continue
				}
				sKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryResourcesCollection, id)
				var sRes dbo4spaceus.HistoryResourceDbo
				sRec := dalrecord.NewRecordWithData(sKey, &sRes)
				if gErr := tx.Get(ctx, sRec); gErr != nil {
					if dalrecord.IsNotFound(gErr) {
						continue
					}
					return zero, gErr
				}
				if sRec.Exists() && sRes.Status == contract4spaceus.HistoryResourceStatusActive && sRes.Tombstone == nil && (sRes.ContributorUID != request.ContributorUID || sRes.ContributorAccountContinuityID != targetContinuity) {
					sRes.SourceVersion = newVer
					sRes.UpdatedAt = nowTrunc
					sRes.AuthorityVersion++
					scrubbedResourcesToUpdate = append(scrubbedResourcesToUpdate, dalrecord.NewRecordWithData(sKey, &sRes))
				}
			}
		}
	}

	// Phase 2: Writes ONLY.
	erasedCount := 0
	for _, rr := range resRecs {
		res := rr.Data().(*dbo4spaceus.HistoryResourceDbo)
		policy, pErr := s.policyForKind(res.Kind)
		retainSlot := pErr == nil && policy.RetainErasureSlotNotice
		wasActiveShared := res.Status == contract4spaceus.HistoryResourceStatusActive &&
			res.Tombstone == nil &&
			res.Visibility == contract4spaceus.HistoryVisibilityShared

		res.Status = contract4spaceus.HistoryResourceStatusTombstoned
		if retainSlot && wasActiveShared {
			res.Tombstone = &contract4spaceus.HistoryTombstone{
				Kind:        contract4spaceus.HistoryTombstoneErasedContributor,
				DeletedAt:   nowTrunc,
				Placeholder: contract4spaceus.ErasedContributorPlaceholderText,
			}
		} else {
			res.Tombstone = &contract4spaceus.HistoryTombstone{
				Kind:      contract4spaceus.HistoryTombstoneDeleted,
				DeletedAt: nowTrunc,
			}
		}
		// Scrub contributor PII and source references so tombstones hold zero content
		// and multi-batch erasure queries advance strictly forward.
		res.ContributorUID = ""
		res.ContributorAccountContinuityID = ""
		res.ContributorContactID = ""
		res.SourceRef = ""
		res.SourceVersion = ""
		res.UpdatedAt = nowTrunc
		res.AuthorityVersion++
		if err := res.Validate(); err != nil {
			return zero, err
		}
		resKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID)
		if err := tx.Set(ctx, dalrecord.NewRecordWithData(resKey, res)); err != nil {
			return zero, err
		}
		erasedCount++
	}

	if activeAdmRec != nil && activeAdmRec.Exists() && activeAdm.Status == contract4spaceus.HistoryAdmissionActive {
		activeAdm.Status = contract4spaceus.HistoryAdmissionEnded
		activeAdm.DepartedAt = &nowTrunc
		activeAdm.AuthorityVersion++
		if err := tx.Set(ctx, activeAdmRec); err != nil {
			return zero, err
		}
	}
	if deleteActivePtr {
		if err := tx.Delete(ctx, ptrKey); err != nil {
			return zero, err
		}
	}

	for _, g := range grantsToRevoke {
		g.Status = contract4spaceus.HistoryGrantRevoked
		g.RevokedAt = &nowTrunc
		g.RevokeReason = "contributor_erased"
		g.AuthorityVersion++
		gKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryGrantsCollection, g.GrantID)
		if err := tx.Set(ctx, dalrecord.NewRecordWithData(gKey, g)); err != nil {
			return zero, err
		}
	}

	for _, r := range reqsToClose {
		r.Status = contract4spaceus.HistoryRequestClosedErasure
		r.ResolvedAt = &nowTrunc
		r.UpdatedAt = nowTrunc
		r.AuthorityVersion++
		rKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryRequestsCollection, r.RequestID)
		if err := tx.Set(ctx, dalrecord.NewRecordWithData(rKey, r)); err != nil {
			return zero, err
		}
	}
	for _, sk := range slotsToDelete {
		if err := tx.Delete(ctx, sk); err != nil {
			return zero, err
		}
	}
	for _, sr := range scrubbedResourcesToUpdate {
		if err := tx.Set(ctx, sr); err != nil {
			return zero, err
		}
	}

	if err := contentMut.Apply(ctx, tx); err != nil {
		return zero, err
	}

	remainingTotal := remainingSourceCopies
	if moreResources {
		remainingTotal++
	}
	if !grantsExhausted {
		remainingTotal++
	}
	if !requestsExhausted {
		remainingTotal++
	}
	complete := remainingTotal == 0

	nextCleanupVer := 1
	if cleanupErr == nil && cleanupRec.Exists() {
		nextCleanupVer = existingCleanup.Version + 1
	}
	newCleanup := &dbo4spaceus.HistoryCleanupDbo{
		CleanupID:                 cleanupID,
		Kind:                      "erase_contributor",
		SpaceID:                   request.SpaceID,
		LineageID:                 snap.LineageID,
		TargetContributorUID:      request.ContributorUID,
		OriginalAccountContinuity: targetContinuity,
		GrantScanCursor:           nextGrantCursor,
		RequestScanCursor:         nextReqCursor,
		GrantsExhausted:           grantsExhausted,
		RequestsExhausted:         requestsExhausted,
		Status:                    dbo4spaceus.HistoryCleanupPending,
		RemainingCleanupCount:     remainingTotal,
		UpdatedAt:                 nowTrunc,
		Version:                   nextCleanupVer,
	}
	if complete {
		newCleanup.Status = dbo4spaceus.HistoryCleanupCompleted
		newCleanup.GrantScanCursor = ""
		newCleanup.RequestScanCursor = ""
		newCleanup.CompletedAt = &nowTrunc
	}
	if err := tx.Set(ctx, dalrecord.NewRecordWithData(cleanupKey, newCleanup)); err != nil {
		return zero, err
	}

	return contract4spaceus.EraseHistoryContributorResult{
		LineageID:             snap.LineageID,
		ContributorUID:        request.ContributorUID,
		ErasedResourceCount:   erasedCount,
		RevokedGrantCount:     len(grantsToRevoke),
		ClosedRequestCount:    len(reqsToClose),
		RemainingCleanupCount: remainingTotal,
		Complete:              complete,
	}, nil
}

func normalizeCleanupBatchLimit(limit int) (int, error) {
	if limit < 0 || limit > contract4spaceus.MaxHistoryCleanupBatchLimit {
		return 0, fmt.Errorf("%w: batchLimit must be between 0 and %d", facade.ErrBadRequest, contract4spaceus.MaxHistoryCleanupBatchLimit)
	}
	if limit == 0 {
		return contract4spaceus.DefaultHistoryCleanupBatchLimit, nil
	}
	return limit, nil
}

func isAccessDenialError(err error) bool {
	return errors.Is(err, facade.ErrForbidden) ||
		errors.Is(err, contract4spaceus.ErrPrivateMembershipForbidden) ||
		errors.Is(err, contract4spaceus.ErrHistoryForbidden) ||
		errors.Is(err, contract4spaceus.ErrSpaceLineageMismatch) ||
		errors.Is(err, contract4spaceus.ErrPrivateMembershipStaleGeneration)
}
