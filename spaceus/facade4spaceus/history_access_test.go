package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

var historyTestGateSeq uint64

// orderEnforcingReadwriteTx wraps a dal.ReadwriteTransaction and fails the test
// immediately if any read or query executes after any mutation in the same transaction.
type orderEnforcingReadwriteTx struct {
	dal.ReadwriteTransaction
	t         testing.TB
	seenWrite bool
}

func (o *orderEnforcingReadwriteTx) checkReadAllowed(op string) {
	o.t.Helper()
	if o.seenWrite {
		o.t.Fatalf("read-before-write violation: %s called after transaction write", op)
	}
}

func (o *orderEnforcingReadwriteTx) Get(ctx context.Context, record dalrecord.Record) error {
	o.checkReadAllowed("Get(" + record.Key().String() + ")")
	return o.ReadwriteTransaction.Get(ctx, record)
}

func (o *orderEnforcingReadwriteTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	o.checkReadAllowed("GetMulti")
	return o.ReadwriteTransaction.GetMulti(ctx, records)
}

func (o *orderEnforcingReadwriteTx) Exists(ctx context.Context, key *dalrecord.Key) (bool, error) {
	o.checkReadAllowed("Exists(" + key.String() + ")")
	return o.ReadwriteTransaction.Exists(ctx, key)
}

func (o *orderEnforcingReadwriteTx) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	o.checkReadAllowed("ExecuteQueryToRecordsReader")
	return o.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, query)
}

func (o *orderEnforcingReadwriteTx) Insert(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error {
	o.seenWrite = true
	return o.ReadwriteTransaction.Insert(ctx, record, opts...)
}

func (o *orderEnforcingReadwriteTx) InsertMulti(ctx context.Context, records []dalrecord.Record, opts ...dal.InsertOption) error {
	o.seenWrite = true
	return o.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

func (o *orderEnforcingReadwriteTx) Set(ctx context.Context, record dalrecord.Record) error {
	o.seenWrite = true
	return o.ReadwriteTransaction.Set(ctx, record)
}

func (o *orderEnforcingReadwriteTx) SetMulti(ctx context.Context, records []dalrecord.Record) error {
	o.seenWrite = true
	return o.ReadwriteTransaction.SetMulti(ctx, records)
}

func (o *orderEnforcingReadwriteTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	o.seenWrite = true
	return o.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (o *orderEnforcingReadwriteTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	o.seenWrite = true
	return o.ReadwriteTransaction.Delete(ctx, key)
}

func (o *orderEnforcingReadwriteTx) DeleteMulti(ctx context.Context, keys []*dalrecord.Key) error {
	o.seenWrite = true
	return o.ReadwriteTransaction.DeleteMulti(ctx, keys)
}

// runOrderedRW executes worker inside db.RunReadwriteTransaction with strict
// read-before-write enforcement.
func runOrderedRW(t testing.TB, db dal.DB, worker func(ctx context.Context, tx dal.ReadwriteTransaction) error) error {
	t.Helper()
	return db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, &orderEnforcingReadwriteTx{ReadwriteTransaction: tx, t: t})
	})
}

// DAL-backed neutral test participants stored under spaces/{spaceID}/ext/spaceus/...
// so every read/write executes in the supplied dal.ReadSession / dal.ReadwriteTransaction
// on both dalgo2memory and the real local-demo Firestore emulator.

const (
	testContinuityCol = "testContinuity"
	testReciprocalCol = "testReciprocal"
	testSourcesCol    = "testHistorySources"
	testDerivedCol    = "testHistoryDerived"
)

type dalTestContinuityDbo struct {
	AccountContinuityID  string            `json:"accountContinuityId" firestore:"accountContinuityId"`
	SpaceID              coretypes.SpaceID `json:"spaceID" firestore:"spaceID"`
	ContactID            string            `json:"contactID" firestore:"contactID"`
	ActorUID             string            `json:"actorUID" firestore:"actorUID"`
	Status               dbmodels.Status   `json:"status" firestore:"status"`
	Roles                []string          `json:"roles" firestore:"roles"`
	MembershipGeneration string            `json:"membershipGeneration" firestore:"membershipGeneration"`
	BindingGeneration    string            `json:"bindingGeneration" firestore:"bindingGeneration"`
	AuthorityEventID     string            `json:"authorityEventID,omitempty" firestore:"authorityEventID,omitempty"`
}

type dalTestReciprocalDbo struct {
	AccountContinuityID  string                                        `json:"accountContinuityId" firestore:"accountContinuityId"`
	AuthorityEventID     string                                        `json:"authorityEventID" firestore:"authorityEventID"`
	SpaceID              coretypes.SpaceID                             `json:"spaceID" firestore:"spaceID"`
	ParentSpaceID        coretypes.SpaceID                             `json:"parentSpaceID" firestore:"parentSpaceID"`
	ActorUID             string                                        `json:"actorUID" firestore:"actorUID"`
	ContactID            string                                        `json:"contactID" firestore:"contactID"`
	SubjectKind          contract4spaceus.PrivateMembershipSubjectKind `json:"subjectKind" firestore:"subjectKind"`
	Roles                []string                                      `json:"roles" firestore:"roles"`
	MembershipGeneration string                                        `json:"membershipGeneration" firestore:"membershipGeneration"`
	BindingGeneration    string                                        `json:"bindingGeneration" firestore:"bindingGeneration"`
	Active               bool                                          `json:"active" firestore:"active"`
}

type dalTestMembershipParticipants struct{}

func (p *dalTestMembershipParticipants) continuityKey(spaceID coretypes.SpaceID, actorUID string) *dalrecord.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(spaceID, const4spaceus.ExtensionID, testContinuityCol, actorUID)
}

func (p *dalTestMembershipParticipants) reciprocalKey(spaceID coretypes.SpaceID, actorUID string) *dalrecord.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(spaceID, const4spaceus.ExtensionID, testReciprocalCol, actorUID)
}

func (p *dalTestMembershipParticipants) ReadContactContinuityInSession(
	ctx context.Context,
	session dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	actorUID string,
	contactID string,
) (contract4spaceus.PrivateContactGenerationSnapshot, error) {
	var dbo dalTestContinuityDbo
	rec := dalrecord.NewRecordWithData(p.continuityKey(spaceID, actorUID), &dbo)
	if err := session.Get(ctx, rec); err != nil {
		if dalrecord.IsNotFound(err) {
			return contract4spaceus.PrivateContactGenerationSnapshot{}, contract4spaceus.ErrPrivateMembershipForbidden
		}
		return contract4spaceus.PrivateContactGenerationSnapshot{}, err
	}
	if !rec.Exists() || (contactID != "" && dbo.ContactID != contactID) {
		return contract4spaceus.PrivateContactGenerationSnapshot{}, contract4spaceus.ErrPrivateMembershipForbidden
	}
	return contract4spaceus.PrivateContactGenerationSnapshot{
		SpaceID:              dbo.SpaceID,
		AccountContinuityID:  dbo.AccountContinuityID,
		ContactID:            dbo.ContactID,
		ActorUID:             dbo.ActorUID,
		Status:               dbo.Status,
		Roles:                slices.Clone(dbo.Roles),
		MembershipGeneration: dbo.MembershipGeneration,
		BindingGeneration:    dbo.BindingGeneration,
		AuthorityEventID:     dbo.AuthorityEventID,
	}, nil
}

func (p *dalTestMembershipParticipants) ReadReciprocalMembershipInSession(
	ctx context.Context,
	session dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	actorUID string,
) (contract4spaceus.PrivateMembershipReciprocalSnapshot, error) {
	var dbo dalTestReciprocalDbo
	rec := dalrecord.NewRecordWithData(p.reciprocalKey(spaceID, actorUID), &dbo)
	if err := session.Get(ctx, rec); err != nil {
		if dalrecord.IsNotFound(err) {
			return contract4spaceus.PrivateMembershipReciprocalSnapshot{}, contract4spaceus.ErrPrivateMembershipForbidden
		}
		return contract4spaceus.PrivateMembershipReciprocalSnapshot{}, err
	}
	if !rec.Exists() {
		return contract4spaceus.PrivateMembershipReciprocalSnapshot{}, contract4spaceus.ErrPrivateMembershipForbidden
	}
	return contract4spaceus.PrivateMembershipReciprocalSnapshot{
		SpaceID:              dbo.SpaceID,
		AccountContinuityID:  dbo.AccountContinuityID,
		ParentSpaceID:        dbo.ParentSpaceID,
		ActorUID:             dbo.ActorUID,
		ContactID:            dbo.ContactID,
		SubjectKind:          dbo.SubjectKind,
		Roles:                slices.Clone(dbo.Roles),
		MembershipGeneration: dbo.MembershipGeneration,
		BindingGeneration:    dbo.BindingGeneration,
		Active:               dbo.Active,
		AuthorityEventID:     dbo.AuthorityEventID,
	}, nil
}

func (p *dalTestMembershipParticipants) PrepareMembershipMutationInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.PrivateMembershipMutationRequest,
) (contract4spaceus.PreparedPrivateMembershipMutation, error) {
	// Phase 1: Reads ONLY.
	space := dbo4spaceus.NewSpaceEntry(request.SpaceID)
	if err := tx.Get(ctx, space.Record); err != nil {
		return nil, err
	}
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(request.SpaceID, const4contactus.ExtensionID, "contacts", request.ContactID)
	var existingContact briefs4contactus.ContactBase
	contactRec := dalrecord.NewRecordWithData(contactKey, &existingContact)
	if err := tx.Get(ctx, contactRec); err != nil && !dalrecord.IsNotFound(err) {
		return nil, err
	}
	var existingCont dalTestContinuityDbo
	if err := tx.Get(ctx, dalrecord.NewRecordWithData(p.continuityKey(request.SpaceID, request.ActorUID), &existingCont)); err != nil && !dalrecord.IsNotFound(err) {
		return nil, err
	}
	var existingRecip dalTestReciprocalDbo
	if err := tx.Get(ctx, dalrecord.NewRecordWithData(p.reciprocalKey(request.SpaceID, request.ActorUID), &existingRecip)); err != nil && !dalrecord.IsNotFound(err) {
		return nil, err
	}

	return &dalPreparedMembershipMutation{
		participants: p,
		space:        space,
		contactKey:   contactKey,
		request:      request,
	}, nil
}

type dalPreparedMembershipMutation struct {
	participants *dalTestMembershipParticipants
	space        dbo4spaceus.SpaceEntry
	contactKey   *dalrecord.Key
	request      contract4spaceus.PrivateMembershipMutationRequest
}

func (m *dalPreparedMembershipMutation) VerifiedEvent() (contract4spaceus.VerifiedPrivateMembershipEvent, error) {
	r := m.request
	return contract4spaceus.VerifiedPrivateMembershipEvent{Action: r.Action, SpaceID: r.SpaceID, ParentSpaceID: r.ParentSpaceID, InviteGate: r.InviteGate, ActorUID: r.ActorUID, AccountContinuityID: r.AccountContinuityID, ContactID: r.ContactID, SubjectKind: r.SubjectKind, Roles: slices.Clone(r.Roles), MembershipGeneration: r.MembershipGeneration, BindingGeneration: r.BindingGeneration, AuthorityEventID: "evt_" + r.MembershipGeneration, OccurredAt: r.OccurredAt}, nil
}

func (m *dalPreparedMembershipMutation) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	req := m.request
	roles := req.Roles
	if len(roles) == 0 {
		roles = []string{"member"}
	}
	isMemberSubject := req.SubjectKind == "" || req.SubjectKind == contract4spaceus.PrivateMembershipSubjectMember

	switch req.Action {
	case contract4spaceus.PrivateMembershipMutationAdmit:
		if isMemberSubject && !slices.Contains(m.space.Data.UserIDs, req.ActorUID) {
			m.space.Data.UserIDs = append(slices.Clone(m.space.Data.UserIDs), req.ActorUID)
			if err := tx.Set(ctx, m.space.Record); err != nil {
				return err
			}
		}
		cb := &briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				UserID:   req.ActorUID,
				Roles:    slices.Clone(roles),
				Joined:   true,
				Gender:   dbmodels.GenderUnknown,
				AgeGroup: dbmodels.AgeGroupAdult,
				Names:    &person.NameFields{FirstName: req.ActorUID},
			},
			Status:               dbmodels.StatusActive,
			MembershipGeneration: req.MembershipGeneration,
			BindingGeneration:    req.BindingGeneration,
		}
		if err := tx.Set(ctx, dalrecord.NewRecordWithData(m.contactKey, cb)); err != nil {
			return err
		}
		cont := &dalTestContinuityDbo{
			SpaceID:              req.SpaceID,
			AccountContinuityID:  req.AccountContinuityID,
			ContactID:            req.ContactID,
			ActorUID:             req.ActorUID,
			Status:               dbmodels.StatusActive,
			Roles:                slices.Clone(roles),
			MembershipGeneration: req.MembershipGeneration,
			BindingGeneration:    req.BindingGeneration,
			AuthorityEventID:     "evt_" + req.MembershipGeneration,
		}
		if err := tx.Set(ctx, dalrecord.NewRecordWithData(m.participants.continuityKey(req.SpaceID, req.ActorUID), cont)); err != nil {
			return err
		}
		subj := req.SubjectKind
		if subj == "" {
			subj = contract4spaceus.PrivateMembershipSubjectMember
		}
		recip := &dalTestReciprocalDbo{
			SpaceID:              req.SpaceID,
			AccountContinuityID:  req.AccountContinuityID,
			ParentSpaceID:        req.ParentSpaceID,
			ActorUID:             req.ActorUID,
			ContactID:            req.ContactID,
			SubjectKind:          subj,
			Roles:                slices.Clone(roles),
			MembershipGeneration: req.MembershipGeneration,
			BindingGeneration:    req.BindingGeneration,
			Active:               true,
			AuthorityEventID:     "evt_" + req.MembershipGeneration,
		}
		return tx.Set(ctx, dalrecord.NewRecordWithData(m.participants.reciprocalKey(req.SpaceID, req.ActorUID), recip))

	case contract4spaceus.PrivateMembershipMutationDepart:
		if isMemberSubject && slices.Contains(m.space.Data.UserIDs, req.ActorUID) {
			filtered := make([]string, 0, len(m.space.Data.UserIDs))
			for _, u := range m.space.Data.UserIDs {
				if u != req.ActorUID {
					filtered = append(filtered, u)
				}
			}
			// Keep creator or placeholder in UserIDs if Space validation requires non-empty UserIDs.
			if len(filtered) > 0 {
				m.space.Data.UserIDs = filtered
				if err := tx.Set(ctx, m.space.Record); err != nil {
					return err
				}
			}
		}
		if err := tx.Delete(ctx, m.contactKey); err != nil {
			return err
		}
		if err := tx.Delete(ctx, m.participants.continuityKey(req.SpaceID, req.ActorUID)); err != nil {
			return err
		}
		return tx.Delete(ctx, m.participants.reciprocalKey(req.SpaceID, req.ActorUID))

	default:
		return fmt.Errorf("unsupported membership mutation action %q", req.Action)
	}
}

type dalTestHistorySourceDbo struct {
	SummaryAccountContinuity map[string]string                  `json:"summaryAccountContinuity,omitempty" firestore:"summaryAccountContinuity,omitempty"`
	SummaryAuthorKeys        []string                           `json:"summaryAuthorKeys,omitempty" firestore:"summaryAuthorKeys,omitempty"`
	AccountContinuityID      string                             `json:"accountContinuityId" firestore:"accountContinuityId"`
	CreatedAt                time.Time                          `json:"createdAt" firestore:"createdAt"`
	Visibility               contract4spaceus.HistoryVisibility `json:"visibility" firestore:"visibility"`
	RoomOpenedAt             *time.Time                         `json:"roomOpenedAt,omitempty" firestore:"roomOpenedAt,omitempty"`
	SessionScheduledEnd      *time.Time                         `json:"sessionScheduledEnd,omitempty" firestore:"sessionScheduledEnd,omitempty"`
	SourceIdentity           string                             `json:"sourceIdentity,omitempty" firestore:"sourceIdentity,omitempty"`

	LineageID         string                               `json:"lineageId" firestore:"lineageId"`
	ResourceID        string                               `json:"resourceID" firestore:"resourceID"`
	SourceRef         string                               `json:"sourceRef" firestore:"sourceRef"`
	SourceVersion     string                               `json:"sourceVersion" firestore:"sourceVersion"`
	StorageGeneration string                               `json:"storageGeneration" firestore:"storageGeneration"`
	Kind              contract4spaceus.HistoryResourceKind `json:"kind" firestore:"kind"`
	ContributorUID    string                               `json:"contributorUID" firestore:"contributorUID"`
	Text              string                               `json:"text,omitempty" firestore:"text,omitempty"`
	SummaryLines      map[string]string                    `json:"summaryLines,omitempty" firestore:"summaryLines,omitempty"`
	StagingOrUnproven bool                                 `json:"stagingOrUnproven,omitempty" firestore:"stagingOrUnproven,omitempty"`
	VersionCounter    int                                  `json:"versionCounter" firestore:"versionCounter"`
}

type dalTestDerivedCopyDbo struct {
	AccountContinuityID string `json:"accountContinuityId" firestore:"accountContinuityId"`
	CopyID              string `json:"copyID" firestore:"copyID"`
	LineageID           string `json:"lineageId" firestore:"lineageId"`
	ResourceID          string `json:"resourceID" firestore:"resourceID"`
	ContributorUID      string `json:"contributorUID" firestore:"contributorUID"`
	RecipientUID        string `json:"recipientUID" firestore:"recipientUID"`
	Text                string `json:"text" firestore:"text"`
}

type dalTestHistorySourceParticipant struct{}

func (s *dalTestHistorySourceParticipant) sourceDocID(lineageID, resourceID string) string {
	return lineageID + "__" + resourceID
}

func (s *dalTestHistorySourceParticipant) sourceKey(spaceID coretypes.SpaceID, lineageID, resourceID string) *dalrecord.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(spaceID, const4spaceus.ExtensionID, testSourcesCol, s.sourceDocID(lineageID, resourceID))
}

func (s *dalTestHistorySourceParticipant) derivedKey(spaceID coretypes.SpaceID, copyID string) *dalrecord.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(spaceID, const4spaceus.ExtensionID, testDerivedCol, copyID)
}

func (s *dalTestHistorySourceParticipant) derivedCollection(spaceID coretypes.SpaceID) dal.CollectionRef {
	parent := dbo4spaceus.NewSpaceModuleKey(spaceID, const4spaceus.ExtensionID)
	return dal.NewCollectionRef(testDerivedCol, "", parent)
}

func (s *dalTestHistorySourceParticipant) sourcesCollection(spaceID coretypes.SpaceID) dal.CollectionRef {
	parent := dbo4spaceus.NewSpaceModuleKey(spaceID, const4spaceus.ExtensionID)
	return dal.NewCollectionRef(testSourcesCol, "", parent)
}

func (s *dalTestHistorySourceParticipant) ReadSourceVersionInSession(
	ctx context.Context,
	session dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	lineageID string,
	resourceID string,
	sourceRef string,
) (contract4spaceus.HistorySourceSnapshot, error) {
	var dbo dalTestHistorySourceDbo
	rec := dalrecord.NewRecordWithData(s.sourceKey(spaceID, lineageID, resourceID), &dbo)
	if err := session.Get(ctx, rec); err != nil {
		return contract4spaceus.HistorySourceSnapshot{}, err
	}
	if !rec.Exists() || (sourceRef != "" && dbo.SourceRef != sourceRef) {
		return contract4spaceus.HistorySourceSnapshot{}, errors.New("source ref mismatch")
	}
	payload := map[string]any{
		"text": dbo.Text,
	}
	if len(dbo.SummaryLines) > 0 {
		cloned := make(map[string]string, len(dbo.SummaryLines))
		for k, v := range dbo.SummaryLines {
			cloned[k] = v
		}
		payload["summaryLines"] = cloned
	}
	return contract4spaceus.HistorySourceSnapshot{
		SpaceID: spaceID, LineageID: dbo.LineageID, ResourceID: dbo.ResourceID, Kind: dbo.Kind,
		OriginalContributorUID: dbo.ContributorUID, OriginalAccountContinuityID: dbo.AccountContinuityID,
		CreatedAt: dbo.CreatedAt, Visibility: dbo.Visibility, RoomOpenedAt: dbo.RoomOpenedAt, SessionScheduledEnd: dbo.SessionScheduledEnd, SourceIdentity: dbo.SourceIdentity,
		SourceRef:         dbo.SourceRef,
		SourceVersion:     dbo.SourceVersion,
		StorageGeneration: dbo.StorageGeneration,
		Payload:           payload,
		StagingOrUnproven: dbo.StagingOrUnproven,
	}, nil
}

func (s *dalTestHistorySourceParticipant) PrepareVisibilityChangeInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	spaceID coretypes.SpaceID,
	lineageID string,
	resource contract4spaceus.HistoryResource,
	targetVisibility contract4spaceus.HistoryVisibility,
) (contract4spaceus.PreparedHistoryContentMutation, error) {
	key := s.sourceKey(spaceID, lineageID, resource.ResourceID)
	var src dalTestHistorySourceDbo
	rec := dalrecord.NewRecordWithData(key, &src)
	if err := tx.Get(ctx, rec); err != nil {
		return nil, err
	}

	var deleteDerivedKeys []*dalrecord.Key
	if targetVisibility == contract4spaceus.HistoryVisibilityPrivate {
		q := dal.From(s.derivedCollection(spaceID)).
			NewQuery().
			WhereField("resourceID", dal.Equal, resource.ResourceID).
			Limit(200).
			SelectIntoRecord(func() dalrecord.Record {
				return dalrecord.NewRecordWithData(
					dalrecord.NewIncompleteKey(testDerivedCol, reflect.String, dbo4spaceus.NewSpaceModuleKey(spaceID, const4spaceus.ExtensionID)),
					&dalTestDerivedCopyDbo{},
				)
			})
		dRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, tx)
		if err != nil {
			return nil, err
		}
		for _, dr := range dRecs {
			d := dr.Data().(*dalTestDerivedCopyDbo)
			if d.LineageID == lineageID && d.RecipientUID != resource.ContributorUID {
				deleteDerivedKeys = append(deleteDerivedKeys, s.derivedKey(spaceID, d.CopyID))
			}
		}
	}

	src.Visibility = targetVisibility
	src.VersionCounter++
	src.SourceVersion = fmt.Sprintf("v%d", src.VersionCounter)
	src.StorageGeneration = fmt.Sprintf("gen_%d", src.VersionCounter)

	return &dalPreparedContentMutation{
		updatedSourceVer: src.SourceVersion,
		recordsToSet:     []dalrecord.Record{dalrecord.NewRecordWithData(key, &src)},
		keysToDelete:     deleteDerivedKeys,
	}, nil
}

func (s *dalTestHistorySourceParticipant) PrepareGrantInvalidationInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	spaceID coretypes.SpaceID,
	lineageID string,
	contributorUID string,
	viewerUID string,
) (contract4spaceus.PreparedHistoryContentMutation, error) {
	q := dal.From(s.derivedCollection(spaceID)).
		NewQuery().
		WhereField("contributorUID", dal.Equal, contributorUID).
		Limit(200).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(testDerivedCol, reflect.String, dbo4spaceus.NewSpaceModuleKey(spaceID, const4spaceus.ExtensionID)),
				&dalTestDerivedCopyDbo{},
			)
		})
	dRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, tx)
	if err != nil {
		return nil, err
	}
	var keys []*dalrecord.Key
	for _, dr := range dRecs {
		d := dr.Data().(*dalTestDerivedCopyDbo)
		if d.LineageID == lineageID && d.RecipientUID == viewerUID {
			keys = append(keys, s.derivedKey(spaceID, d.CopyID))
		}
	}
	return &dalPreparedContentMutation{keysToDelete: keys}, nil
}

func (s *dalTestHistorySourceParticipant) PrepareDeleteResourceContentInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	spaceID coretypes.SpaceID,
	lineageID string,
	resource contract4spaceus.HistoryResource,
	batchLimit int,
) (contract4spaceus.PreparedHistoryContentMutation, error) {
	var keysToDelete []*dalrecord.Key
	srcKey := s.sourceKey(spaceID, lineageID, resource.ResourceID)
	var src dalTestHistorySourceDbo
	srcRec := dalrecord.NewRecordWithData(srcKey, &src)
	if err := tx.Get(ctx, srcRec); err != nil && !dalrecord.IsNotFound(err) {
		return nil, err
	} else if err == nil && srcRec.Exists() {
		keysToDelete = append(keysToDelete, srcKey)
	}

	q := dal.From(s.derivedCollection(spaceID)).
		NewQuery().
		WhereField("resourceID", dal.Equal, resource.ResourceID).
		Limit(200).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(testDerivedCol, reflect.String, dbo4spaceus.NewSpaceModuleKey(spaceID, const4spaceus.ExtensionID)),
				&dalTestDerivedCopyDbo{},
			)
		})
	dRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, tx)
	if err != nil {
		return nil, err
	}
	var matching []*dalrecord.Key
	for _, dr := range dRecs {
		d := dr.Data().(*dalTestDerivedCopyDbo)
		if d.LineageID == lineageID {
			matching = append(matching, s.derivedKey(spaceID, d.CopyID))
		}
	}

	remaining := 0
	if len(matching) > batchLimit {
		remaining = len(matching) - batchLimit
		matching = matching[:batchLimit]
	}
	keysToDelete = append(keysToDelete, matching...)

	return &dalPreparedContentMutation{
		remainingCopies: remaining,
		keysToDelete:    keysToDelete,
	}, nil
}

func (s *dalTestHistorySourceParticipant) PrepareEraseContributorContentInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	spaceID coretypes.SpaceID,
	lineageID string,
	target contract4spaceus.HistoryContributorErasureTarget,
	batchLimit int,
) (contract4spaceus.PreparedHistoryContentMutation, error) {
	contributorUID := target.ContributorUID
	authorKey := dbo4spaceus.HistorySlotDigest(contributorUID, target.AccountContinuityID)
	var keysToDelete []*dalrecord.Key
	var recordsToSet []dalrecord.Record
	remaining := 0

	// 1. Contributor's own raw source items (check-ins, comments, etc.).
	srcQuery := dal.From(s.sourcesCollection(spaceID)).
		NewQuery().
		WhereField("contributorUID", dal.Equal, contributorUID).
		WhereField("accountContinuityId", dal.Equal, target.AccountContinuityID).
		WhereField("lineageId", dal.Equal, lineageID).
		Limit(batchLimit + 1).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(testSourcesCol, reflect.String, dbo4spaceus.NewSpaceModuleKey(spaceID, const4spaceus.ExtensionID)),
				&dalTestHistorySourceDbo{},
			)
		})
	srcRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, srcQuery, tx)
	if err != nil {
		return nil, err
	}
	var matchingSrc []*dalrecord.Key
	for _, sr := range srcRecs {
		src := sr.Data().(*dalTestHistorySourceDbo)
		if src.LineageID == lineageID {
			matchingSrc = append(matchingSrc, s.sourceKey(spaceID, lineageID, src.ResourceID))
		}
	}
	if len(matchingSrc) > batchLimit {
		remaining += len(matchingSrc) - batchLimit
		matchingSrc = matchingSrc[:batchLimit]
	}
	keysToDelete = append(keysToDelete, matchingSrc...)

	// 2. Scrub contributor lines from saved session summaries in the same lineage.
	sumQuery := dal.From(s.sourcesCollection(spaceID)).
		NewQuery().
		WhereField("kind", dal.Equal, string(contract4spaceus.HistoryResourceKindSummary)).
		WhereArrayContains("summaryAuthorKeys", authorKey).
		WhereField("lineageId", dal.Equal, lineageID).
		Limit(batchLimit + 1).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(testSourcesCol, reflect.String, dbo4spaceus.NewSpaceModuleKey(spaceID, const4spaceus.ExtensionID)),
				&dalTestHistorySourceDbo{},
			)
		})
	sumRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, sumQuery, tx)
	if err != nil {
		return nil, err
	}
	var summaryUpdates []dalrecord.Record
	for _, sr := range sumRecs {
		sum := sr.Data().(*dalTestHistorySourceDbo)
		if sum.LineageID == lineageID && len(sum.SummaryLines) > 0 {
			if _, exists := sum.SummaryLines[contributorUID]; exists && sum.SummaryAccountContinuity[contributorUID] == target.AccountContinuityID {
				copied := *sum
				copied.SummaryLines = make(map[string]string, len(sum.SummaryLines))
				copied.SummaryAccountContinuity = make(map[string]string, len(sum.SummaryAccountContinuity))
				for uid, cont := range sum.SummaryAccountContinuity {
					if uid != contributorUID {
						copied.SummaryAccountContinuity[uid] = cont
					}
				}
				copied.SummaryAuthorKeys = nil
				for _, key := range sum.SummaryAuthorKeys {
					if key != authorKey {
						copied.SummaryAuthorKeys = append(copied.SummaryAuthorKeys, key)
					}
				}
				for k, v := range sum.SummaryLines {
					if k != contributorUID {
						copied.SummaryLines[k] = v
					}
				}
				copied.VersionCounter++
				copied.SourceVersion = fmt.Sprintf("v%d", copied.VersionCounter)
				copied.StorageGeneration = fmt.Sprintf("gen_%d", copied.VersionCounter)
				summaryUpdates = append(summaryUpdates, dalrecord.NewRecordWithData(s.sourceKey(spaceID, lineageID, copied.ResourceID), &copied))
			}
		}
	}
	if len(summaryUpdates) > batchLimit {
		remaining += len(summaryUpdates) - batchLimit
		summaryUpdates = summaryUpdates[:batchLimit]
	}
	updatedResVers := make(map[string]string, len(summaryUpdates))
	for _, sr := range summaryUpdates {
		sum := sr.Data().(*dalTestHistorySourceDbo)
		updatedResVers[sum.ResourceID] = sum.SourceVersion
	}
	recordsToSet = append(recordsToSet, summaryUpdates...)

	// 3. Derived copies authored by contributor.
	derQuery := dal.From(s.derivedCollection(spaceID)).
		NewQuery().
		WhereField("contributorUID", dal.Equal, contributorUID).
		WhereField("accountContinuityId", dal.Equal, target.AccountContinuityID).
		WhereField("lineageId", dal.Equal, lineageID).
		Limit(batchLimit + 1).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(testDerivedCol, reflect.String, dbo4spaceus.NewSpaceModuleKey(spaceID, const4spaceus.ExtensionID)),
				&dalTestDerivedCopyDbo{},
			)
		})
	derRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, derQuery, tx)
	if err != nil {
		return nil, err
	}
	var matchingDer []*dalrecord.Key
	for _, dr := range derRecs {
		d := dr.Data().(*dalTestDerivedCopyDbo)
		if d.LineageID == lineageID {
			matchingDer = append(matchingDer, s.derivedKey(spaceID, d.CopyID))
		}
	}
	if len(matchingDer) > batchLimit {
		remaining += len(matchingDer) - batchLimit
		matchingDer = matchingDer[:batchLimit]
	}
	keysToDelete = append(keysToDelete, matchingDer...)

	return &dalPreparedContentMutation{
		updatedResourceVers: updatedResVers,
		remainingCopies:     remaining,
		recordsToSet:        recordsToSet,
		keysToDelete:        keysToDelete,
	}, nil
}

type dalPreparedContentMutation struct {
	updatedSourceVer    string
	updatedResourceVers map[string]string
	remainingCopies     int
	recordsToSet        []dalrecord.Record
	keysToDelete        []*dalrecord.Key
}

func (m *dalPreparedContentMutation) UpdatedSourceVersion() string {
	return m.updatedSourceVer
}

func (m *dalPreparedContentMutation) UpdatedResourceSourceVersions() map[string]string {
	return m.updatedResourceVers
}

func (m *dalPreparedContentMutation) RemainingCopies() int {
	return m.remainingCopies
}

func (m *dalPreparedContentMutation) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	for _, rec := range m.recordsToSet {
		if err := tx.Set(ctx, rec); err != nil {
			return err
		}
	}
	for _, k := range m.keysToDelete {
		if err := tx.Delete(ctx, k); err != nil {
			return err
		}
	}
	return nil
}

// historyTestHarness wires NativeHistoryService with real DAL-backed neutral
// participants, ChildSpaceLifecycleAuthority, and PrivateMembershipProofAuthority.
type historyTestHarness struct {
	t                 testing.TB
	db                dal.DB
	gate              string
	parentID          coretypes.SpaceID
	spaceID           coretypes.SpaceID
	lineageID         string
	lifecycleEpoch    string
	reservedSystemUID string
	systemContactID   string
	membershipStore   *dalTestMembershipParticipants
	sourceStore       *dalTestHistorySourceParticipant
	lifecycleAuth     contract4spaceus.ChildSpaceLifecycleAuthority
	membershipAuth    contract4spaceus.PrivateMembershipProofAuthority
	svc               *NativeHistoryService
}

func newHistoryTestHarness(t testing.TB, db dal.DB, suffix string) *historyTestHarness {
	t.Helper()
	seq := atomic.AddUint64(&historyTestGateSeq, 1)
	if suffix == "" {
		suffix = fmt.Sprintf("%d", seq)
	} else {
		suffix = fmt.Sprintf("%s_%d", suffix, seq)
	}

	gate := "test.nh.gate." + suffix
	parentID := coretypes.SpaceID("nh_parent_" + suffix)
	spaceID := coretypes.SpaceID("nh_group_" + suffix)
	reservedSysUID := "sys_nh_" + suffix
	sysContactID := "sys_contact_" + suffix

	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:                gate,
		ReservedSpaceIDs:    []coretypes.SpaceID{parentID},
		RequiredSpaceType:   coretypes.SpaceTypeCompany,
		RequiredMarker:      "nh_marker_" + suffix,
		ReservedRoles:       []string{"nh-system", "mentor"},
		RoleOnlyInviteRoles: []string{"mentor"},
	}))

	holder := accountguard.NewHolder()
	guardPol, err := sneatauth.NewReservedExternalUIDPolicy([]string{reservedSysUID})
	require.NoError(t, err)
	require.NoError(t, holder.Install(guardPol))

	prevBootstrap := getContactusBootstrapContributor()
	resetContactusBootstrapContributorForTest()
	RegisterContactusBootstrapContributor(&testBootstrapContactContributor{})
	t.Cleanup(func() {
		contributorMu.Lock()
		contactusBootstrapContributor = prevBootstrap
		contributorMu.Unlock()
	})

	creatorUID := "group_creator_" + suffix
	seedPrivateUser(t, db, creatorUID)

	now := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	bootRes, err := BootstrapReservedSpace(context.Background(), db, contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         parentID,
		SpaceType:       coretypes.SpaceTypeCompany,
		Title:           "NH Parent Company " + suffix,
		Gate:            gate,
		Marker:          "nh_marker_" + suffix,
		OwnerUserID:     creatorUID,
		ReservedUserID:  reservedSysUID,
		SystemContactID: sysContactID,
		SystemRoles:     []string{"nh-system"},
	})
	require.NoError(t, err)
	require.True(t, bootRes.Created)

	epoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	lineageID, err := dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)

	child := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
		InviteGate:     gate,
		LifecycleEpoch: epoch,
		LineageID:      lineageID,
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:          coretypes.SpaceTypeGroup,
			Title:         "NH Peer Group " + suffix,
			Status:        dbmodels.StatusActive,
			ParentSpaceID: string(parentID),
		},
		WithUserIDs: dbmodels.WithUserIDs{UserIDs: []string{reservedSysUID}},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: now},
			CreatedByField: with.CreatedByField{CreatedBy: reservedSysUID},
		},
	})
	systemUser := dbo4userus.NewUserEntry(reservedSysUID)
	require.NoError(t, db.Get(context.Background(), systemUser.Record))
	child.Data.CreatedByAccountContinuityID = systemUser.Data.AccountContinuityID
	child.Data.CountryID = with.UnknownCountryID
	child.Data.IncreaseVersion(now, reservedSysUID)

	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, child.Record)
	}))

	memStore := &dalTestMembershipParticipants{}
	srcStore := &dalTestHistorySourceParticipant{}
	lifecycleAuth := NewChildSpaceLifecycleAuthority()
	membershipAuth := NewPrivateMembershipProofAuthority(PrivateMembershipProofAuthorityConfig{
		ContactContinuityReader: memStore,
		ReciprocalReader:        memStore,
		AccountGuardHolder:      holder,
		ForbidUserSpaceBriefs:   true,
	})

	svc, err := NewNativeHistoryService(NativeHistoryServiceConfig{
		MembershipAuthority:           membershipAuth,
		ContactMutationParticipant:    memStore,
		ReciprocalMutationParticipant: memStore,
		LifecycleAuthority:            lifecycleAuth,
		SourceParticipant:             srcStore,
		AccountGuardHolder:            holder,
		CursorSecret:                  []byte("0123456789abcdef0123456789abcdef"),
	})
	require.NoError(t, err)

	return &historyTestHarness{
		t:                 t,
		db:                db,
		gate:              gate,
		parentID:          parentID,
		spaceID:           spaceID,
		lineageID:         lineageID,
		lifecycleEpoch:    epoch,
		reservedSystemUID: reservedSysUID,
		systemContactID:   sysContactID,
		membershipStore:   memStore,
		sourceStore:       srcStore,
		lifecycleAuth:     lifecycleAuth,
		membershipAuth:    membershipAuth,
		svc:               svc,
	}
}

func seedPrivateUser(t testing.TB, db dal.DB, uid string) {
	t.Helper()
	now := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	u := dbo4userus.NewUserEntry(uid)
	if err := db.Get(context.Background(), u.Record); err == nil && u.Record.Exists() {
		return
	}
	var err error
	u.Data.AccountContinuityID, err = dbo4userus.NewAccountContinuityID()
	require.NoError(t, err)
	u.Data.Type = briefs4contactus.ContactTypePerson
	u.Data.Status = dbmodels.StatusActive
	u.Data.Gender = dbmodels.GenderUnknown
	u.Data.AgeGroup = dbmodels.AgeGroupAdult
	u.Data.Names = &person.NameFields{FirstName: uid}
	u.Data.CountryID = with.UnknownCountryID
	u.Data.CreatedAt = now
	u.Data.CreatedBy = uid
	u.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "sneat.Test", RemoteAddr: "127.0.0.1"},
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, u.Record)
	}))
}

func (h *historyTestHarness) admitMemberAtomically(
	uid string,
	contactID string,
	mgen string,
	bgen string,
	admittedAt time.Time,
	subjectKind contract4spaceus.PrivateMembershipSubjectKind,
	roles []string,
) contract4spaceus.HistoryAdmission {
	h.t.Helper()
	seedPrivateUser(h.t, h.db, uid)

	var admission contract4spaceus.HistoryAdmission
	err := runOrderedRW(h.t, h.db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		// Phase 1: Prepare ALL participants (reads ONLY).
		histPlan, hErr := h.svc.PrepareBeginHistoryAdmissionInTransaction(ctx, tx, contract4spaceus.BeginHistoryAdmissionRequest{
			SpaceID:              h.spaceID,
			ExpectedLineageID:    h.lineageID,
			ExpectedGate:         h.gate,
			AdmissionID:          "adm_" + uid + "_" + mgen,
			ViewerUID:            uid,
			ContactID:            contactID,
			MembershipGeneration: mgen,
			BindingGeneration:    bgen,
			AdmittedAt:           admittedAt,
			SubjectKind:          subjectKind, Roles: roles,
		})
		if hErr != nil {
			return hErr
		}

		// Phase 2: Apply ALL participants (writes ONLY).
		if err := histPlan.Apply(ctx, tx); err != nil {
			return err
		}
		admission = histPlan.Admission()
		return nil
	})
	require.NoError(h.t, err)
	return admission
}

func (h *historyTestHarness) departMemberAtomically(uid, contactID string, departedAt time.Time) (contract4spaceus.HistoryAdmission, int) {
	h.t.Helper()
	var departed contract4spaceus.HistoryAdmission
	var revokedGrants int
	err := runOrderedRW(h.t, h.db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		depPlan, dErr := h.svc.PrepareEndHistoryAdmissionInTransaction(ctx, tx, contract4spaceus.EndHistoryAdmissionRequest{
			SpaceID:           h.spaceID,
			ExpectedLineageID: h.lineageID,
			ViewerUID:         uid,
			DepartedAt:        departedAt,
		})
		if dErr != nil {
			return dErr
		}
		if err := depPlan.Apply(ctx, tx); err != nil {
			return err
		}
		departed = depPlan.Admission()
		revokedGrants = depPlan.RevokedGrantCount()
		return nil
	})
	require.NoError(h.t, err)
	return departed, revokedGrants
}

func (h *historyTestHarness) registerContribution(
	resourceID string,
	kind contract4spaceus.HistoryResourceKind,
	contributorUID string,
	createdAt time.Time,
	visibility contract4spaceus.HistoryVisibility,
	text string,
	summaryLines map[string]string,
) contract4spaceus.HistoryResource {
	h.t.Helper()
	sourceRef := "src/" + resourceID
	user := dbo4userus.NewUserEntry(contributorUID)
	require.NoError(h.t, h.db.Get(context.Background(), user.Record))
	actualVisibility := visibility
	if actualVisibility == "" {
		actualVisibility = contract4spaceus.HistoryVisibilityShared
	}
	summaryAccounts := make(map[string]string, len(summaryLines))
	var summaryKeys []string
	for uid := range summaryLines {
		u := dbo4userus.NewUserEntry(uid)
		require.NoError(h.t, h.db.Get(context.Background(), u.Record))
		summaryAccounts[uid] = u.Data.AccountContinuityID
		summaryKeys = append(summaryKeys, dbo4spaceus.HistorySlotDigest(uid, u.Data.AccountContinuityID))
	}
	var room, end *time.Time
	if kind == contract4spaceus.HistoryResourceKindComment {
		r, e := createdAt.Add(-time.Hour), createdAt
		room, end = &r, &e
	}

	srcRec := dalrecord.NewRecordWithData(
		h.sourceStore.sourceKey(h.spaceID, h.lineageID, resourceID),
		&dalTestHistorySourceDbo{
			LineageID:           h.lineageID,
			ResourceID:          resourceID,
			SourceRef:           sourceRef,
			SourceVersion:       "v1",
			StorageGeneration:   "gen_1",
			Kind:                kind,
			ContributorUID:      contributorUID,
			AccountContinuityID: user.Data.AccountContinuityID, CreatedAt: createdAt, Visibility: actualVisibility, RoomOpenedAt: room, SessionScheduledEnd: end,
			Text:                     text,
			SummaryLines:             summaryLines,
			SummaryAccountContinuity: summaryAccounts, SummaryAuthorKeys: summaryKeys,
			VersionCounter: 1,
		},
	)

	var registered contract4spaceus.HistoryResource
	err := runOrderedRW(h.t, h.db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		// Seed source first in its own setup or read-then-write? Wait: in production,
		// PrepareRegisterHistoryResourceInTransaction reads existing source or prepares
		// before writing. Let's check if source already exists in tx; if not, insert it
		// in a setup tx so ReadSourceVersionInSession reads it cleanly during Phase 1!
		return tx.Set(ctx, srcRec)
	})
	require.NoError(h.t, err)

	err = runOrderedRW(h.t, h.db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, pErr := h.svc.PrepareRegisterHistoryResourceInTransaction(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{
			SpaceID:           h.spaceID,
			ExpectedLineageID: h.lineageID,
			ResourceID:        resourceID,
			Kind:              kind,
			ActorUID:          contributorUID,
			ContributorUID:    contributorUID,
			SourceRef:         sourceRef,
			SourceVersion:     "v1",
			CreatedAt:         createdAt,
			Now:               createdAt,
			InitialVisibility: visibility,
			RoomOpenedAt:      room, SessionScheduledEnd: end,
		})
		if pErr != nil {
			return pErr
		}
		if err := plan.Apply(ctx, tx); err != nil {
			return err
		}
		registered = plan.Resource()
		return nil
	})
	require.NoError(h.t, err)
	return registered
}

func (h *historyTestHarness) seedDerivedCopy(copyID, resourceID, contributorUID, recipientUID, text string) {
	user := dbo4userus.NewUserEntry(contributorUID)
	require.NoError(h.t, h.db.Get(context.Background(), user.Record))
	h.t.Helper()
	rec := dalrecord.NewRecordWithData(
		h.sourceStore.derivedKey(h.spaceID, copyID),
		&dalTestDerivedCopyDbo{
			CopyID:              copyID,
			AccountContinuityID: user.Data.AccountContinuityID,
			LineageID:           h.lineageID,
			ResourceID:          resourceID,
			ContributorUID:      contributorUID,
			RecipientUID:        recipientUID,
			Text:                text,
		},
	)
	require.NoError(h.t, runOrderedRW(h.t, h.db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, rec)
	}))
}

func TestNativeHistory_SharedDefaultAndVisibilityToggleWhileBothActive(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "vis")

	tJoinA := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	tJoinB := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "mgen_a1", "bgen_a1", tJoinA, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mgen_b1", "bgen_b1", tJoinB, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	// Older shared item (Nov 02) + recent item omitting InitialVisibility (Nov 14 -> defaults to shared).
	olderRes := h.registerContribution("checkin_old_shared", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC), "", "Alice Nov 2 shared check-in", nil)
	require.Equal(t, contract4spaceus.HistoryVisibilityShared, olderRes.Visibility)

	recentRes := h.registerContribution("checkin_recent_default", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC), "", "Alice Nov 14 default shared check-in", nil)
	require.Equal(t, contract4spaceus.HistoryVisibilityShared, recentRes.Visibility)

	// Grant Bob access to Alice's older shared history so we also verify that
	// flipping an older item to private revokes access EVEN while Bob holds an active grant!
	var req contract4spaceus.HistoryRequest
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		req, err = h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID:        h.spaceID,
			ViewerUID:      "bob",
			ContributorUID: "alice",
			Now:            tJoinB.Add(time.Minute),
		})
		return err
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.ResolveHistoryRequest(ctx, tx, contract4spaceus.ResolveHistoryRequestInput{
			SpaceID:   h.spaceID,
			RequestID: req.RequestID,
			ActorUID:  "alice",
			Action:    contract4spaceus.HistoryRequestActionGrant,
			Now:       tJoinB.Add(2 * time.Minute),
		})
		return err
	}))

	// Bob currently sees BOTH items and publication for [alice, bob] succeeds.
	bobBefore, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID:   h.spaceID,
		ViewerUID: "bob",
		Now:       tJoinB.Add(3 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, bobBefore.Items, 2)
	h.seedDerivedCopy("der_bob_recent", recentRes.ResourceID, "alice", "bob", "cached projection")

	pubProof, err := h.testAuthorizeHistoryPublication(context.Background(), db, contract4spaceus.AuthorizeHistoryPublicationRequest{
		SpaceID:           h.spaceID,
		ExpectedLineageID: h.lineageID,
		AudienceMode:      contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
		RecipientUIDs:     []string{"alice", "bob"},
		Resources:         []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: recentRes.ResourceID}},
		Now:               tJoinB.Add(3 * time.Minute),
	})
	require.NoError(t, err)
	require.True(t, pubProof.IsVerifiedByCore())

	// Non-owner Bob cannot toggle Alice's visibility (AC: pg-private-checkin).
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, sErr := h.svc.SetItemVisibility(ctx, tx, contract4spaceus.SetHistoryVisibilityRequest{
			SpaceID:          h.spaceID,
			ResourceID:       recentRes.ResourceID,
			ActorUID:         "bob",
			TargetVisibility: contract4spaceus.HistoryVisibilityPrivate,
			Now:              tJoinB.Add(4 * time.Minute),
		})
		return sErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)

	// Alice flips BOTH recentRes and olderRes to private while BOTH Alice and Bob remain active.
	for _, id := range []string{recentRes.ResourceID, olderRes.ResourceID} {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			updated, sErr := h.svc.SetItemVisibility(ctx, tx, contract4spaceus.SetHistoryVisibilityRequest{
				SpaceID:          h.spaceID,
				ResourceID:       id,
				ActorUID:         "alice",
				TargetVisibility: contract4spaceus.HistoryVisibilityPrivate,
				Now:              tJoinB.Add(5 * time.Minute),
			})
			require.NoError(t, sErr)
			require.Equal(t, contract4spaceus.HistoryVisibilityPrivate, updated.Visibility)
			return nil
		}))
	}

	// Bob's direct-ID reads for private items and nonexistent items return identical ErrHistoryNotFound.
	_, errPrivDirect := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID:    h.spaceID,
		ViewerUID:  "bob",
		ResourceID: recentRes.ResourceID,
		Now:        tJoinB.Add(6 * time.Minute),
	})
	_, errOlderPrivDirect := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID:    h.spaceID,
		ViewerUID:  "bob",
		ResourceID: olderRes.ResourceID,
		Now:        tJoinB.Add(6 * time.Minute),
	})
	_, errMissingDirect := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID:    h.spaceID,
		ViewerUID:  "bob",
		ResourceID: "does_not_exist_999",
		Now:        tJoinB.Add(6 * time.Minute),
	})
	require.ErrorIs(t, errPrivDirect, contract4spaceus.ErrHistoryNotFound)
	require.ErrorIs(t, errOlderPrivDirect, contract4spaceus.ErrHistoryNotFound)
	require.ErrorIs(t, errMissingDirect, contract4spaceus.ErrHistoryNotFound)
	assert.Equal(t, errMissingDirect.Error(), errPrivDirect.Error())

	// Bob's list view has zero items AND zero earlier-summary counts (no private count leak).
	bobAfter, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID:   h.spaceID,
		ViewerUID: "bob",
		Now:       tJoinB.Add(6 * time.Minute),
	})
	require.NoError(t, err)
	require.Empty(t, bobAfter.Items)
	require.Empty(t, bobAfter.EarlierSummaries)

	// Derived copy for Bob was invalidated in the same transaction as SetItemVisibility(private).
	var cachedCopy dalTestDerivedCopyDbo
	copyErr := db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.derivedKey(h.spaceID, "der_bob_recent"), &cachedCopy))
	require.True(t, dalrecord.IsNotFound(copyErr), "non-owner derived projection must be deleted when item turns private")

	// Publication proof for [alice, bob] is now refused, while [alice] alone succeeds.
	_, err = h.testAuthorizeHistoryPublication(context.Background(), db, contract4spaceus.AuthorizeHistoryPublicationRequest{
		SpaceID:           h.spaceID,
		ExpectedLineageID: h.lineageID,
		AudienceMode:      contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
		RecipientUIDs:     []string{"alice", "bob"},
		Resources:         []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: recentRes.ResourceID}},
		Now:               tJoinB.Add(6 * time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)

	authorProof, err := h.testAuthorizeHistoryPublication(context.Background(), db, contract4spaceus.AuthorizeHistoryPublicationRequest{
		SpaceID:           h.spaceID,
		ExpectedLineageID: h.lineageID,
		AudienceMode:      contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
		RecipientUIDs:     []string{"alice"},
		Resources:         []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: recentRes.ResourceID}},
		Now:               tJoinB.Add(6 * time.Minute),
	})
	require.NoError(t, err)
	require.True(t, authorProof.IsVerifiedByCore())

	// Alice still sees both her private items.
	aliceView, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID:   h.spaceID,
		ViewerUID: "alice",
		Now:       tJoinB.Add(6 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, aliceView.Items, 2)
}

func TestNativeHistory_ExactSevenDayWindowPrecisionAndSessionCommentWindow(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "window")

	tAlice := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "mgen_a1", "bgen_a1", tAlice, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	// Alice contributes items around the exact 604800s boundary for admission at 2026-11-15 10:00:00 UTC:
	// - Nov 01 10:00:00 (older shared)
	// - Nov 02 10:00:00 (older PRIVATE — must NOT be counted in EarlierSummaries)
	// - Nov 08 09:59:59.999999 (1 microsecond older than 604800s -> outside window, counted in EarlierSummaries)
	// - Nov 08 10:00:00.000000 (exact -604800s inclusive -> INSIDE window!)
	// - Nov 14 10:00:00.000000 (recent shared -> INSIDE window)
	// - Nov 14 11:00:00.000000 (generic resource kind -> AllowRoleHolderRead: false)
	h.registerContribution("ci_nov01_shared", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Nov 01 shared", nil)
	h.registerContribution("ci_nov02_private", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityPrivate, "Nov 02 secret", nil)
	h.registerContribution("ci_boundary_minus_1us", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 8, 9, 59, 59, 999999000, time.UTC), contract4spaceus.HistoryVisibilityShared, "1us outside", nil)
	h.registerContribution("ci_boundary_exact", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Exact 7d boundary", nil)
	h.registerContribution("ci_nov14_shared", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Nov 14 shared", nil)
	h.registerContribution("gen_nov14_member_only", contract4spaceus.HistoryResourceKindGeneric, "alice",
		time.Date(2026, 11, 14, 11, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Member-only generic", nil)

	tAdmitN := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("newcomer", "c_new", "mgen_n1", "bgen_n1", tAdmitN, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	resN, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID:   h.spaceID,
		ViewerUID: "newcomer",
		Now:       tAdmitN.Add(time.Minute),
	})
	require.NoError(t, err)
	var gotIDs []string
	for _, it := range resN.Items {
		gotIDs = append(gotIDs, it.ResourceID)
	}
	// Chronological order: ci_boundary_exact, ci_nov14_shared, gen_nov14_member_only.
	require.Equal(t, []string{"ci_boundary_exact", "ci_nov14_shared", "gen_nov14_member_only"}, gotIDs)

	// EarlierSummaries includes ONLY the 2 older shared items (Nov 01 + Nov 08 09:59:59.999999), never Nov 02 private!
	require.Len(t, resN.EarlierSummaries, 1)
	require.Equal(t, contract4spaceus.EarlierHistorySummary{
		ContributorUID: "alice",
		TotalShared:    2,
		Months:         []contract4spaceus.EarlierHistoryMonthCount{{Month: "2026-11", Count: 2}},
		HasOpenRequest: false,
		CanRequest:     true,
	}, resN.EarlierSummaries[0])

	// Direct-ID reads for older shared, older private, 1us-outside, and nonexistent all return identical ErrHistoryNotFound.
	for _, deniedID := range []string{"ci_nov01_shared", "ci_nov02_private", "ci_boundary_minus_1us", "nonexistent_id"} {
		_, dErr := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
			SpaceID:    h.spaceID,
			ViewerUID:  "newcomer",
			ResourceID: deniedID,
			Now:        tAdmitN.Add(time.Minute),
		})
		require.ErrorIs(t, dErr, contract4spaceus.ErrHistoryNotFound, "resource %s must return ErrHistoryNotFound", deniedID)
	}

	// Sub-microsecond nanosecond admission timestamp (10:00:00.000000500) ceilings to
	// 10:00:00.000001 so microsecond persistence never widens the 7-day window!
	tAdmitSubMicro := time.Date(2026, 11, 15, 10, 0, 0, 500, time.UTC)
	admSub := h.admitMemberAtomically("submicro_viewer", "c_sub", "mgen_s1", "bgen_s1", tAdmitSubMicro, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	require.Equal(t, time.Date(2026, 11, 15, 10, 0, 0, 1000, time.UTC), admSub.AdmittedAt)
	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID:    h.spaceID,
		ViewerUID:  "submicro_viewer",
		ResourceID: "ci_boundary_exact", // 10:00:00.000000 is now 604800.000001s old -> outside!
		Now:        tAdmitN.Add(time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)

	// Role-holder (mentor) sees AllowRoleHolderRead kinds in window, cannot see generic, and gets CanRequest: false.
	h.admitMemberAtomically("mentor_1", "c_mentor", "mgen_m1", "bgen_m1", tAdmitN, contract4spaceus.PrivateMembershipSubjectRoleHolder, []string{"mentor"})
	mentorRes, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID:      h.spaceID,
		ViewerUID:    "mentor_1",
		SubjectKind:  contract4spaceus.PrivateMembershipSubjectRoleHolder,
		RequiredRole: "mentor",
		Now:          tAdmitN.Add(time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, mentorRes.Items, 2) // ci_nov14_shared and ci_boundary_exact (gen_nov14_member_only excluded)
	require.Len(t, mentorRes.EarlierSummaries, 1)
	require.False(t, mentorRes.EarlierSummaries[0].CanRequest)

	// Session comment 7-day window (AC: pg-comment-window):
	// Room opens 2026-11-03 17:50 UTC, scheduled end 2026-11-03 19:20 UTC -> deadline 2026-11-10 19:20 UTC.
	roomOpen := time.Date(2026, 11, 3, 17, 50, 0, 0, time.UTC)
	schedEnd := time.Date(2026, 11, 3, 19, 20, 0, 0, time.UTC)

	aliceUser := dbo4userus.NewUserEntry("alice")
	require.NoError(t, db.Get(context.Background(), aliceUser.Record))
	seedCommentSource := func(resID string) {
		created := time.Date(2026, 11, 10, 19, 19, 0, 0, time.UTC)
		if resID == "cmt_before_open" {
			created = roomOpen.Add(-time.Second)
		}
		if resID == "cmt_1921_late" {
			created = created.Add(2 * time.Minute)
		}
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, dalrecord.NewRecordWithData(
				h.sourceStore.sourceKey(h.spaceID, h.lineageID, resID),
				&dalTestHistorySourceDbo{
					LineageID: h.lineageID, ResourceID: resID, SourceRef: "src/" + resID,
					SourceVersion: "v1", StorageGeneration: "gen_1",
					Kind: contract4spaceus.HistoryResourceKindComment, ContributorUID: "alice",
					Text: "Session note", VersionCounter: 1,
					CreatedAt: created, Visibility: contract4spaceus.HistoryVisibilityShared, AccountContinuityID: aliceUser.Data.AccountContinuityID, RoomOpenedAt: &roomOpen, SessionScheduledEnd: &schedEnd,
				},
			))
		}))
	}

	// 1. Before room opened (17:49:59) -> rejected.
	seedCommentSource("cmt_before_open")
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, cErr := h.svc.RegisterHistoryResource(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: "cmt_before_open", Kind: contract4spaceus.HistoryResourceKindComment,
			ActorUID: "alice", ContributorUID: "alice", SourceRef: "src/cmt_before_open", SourceVersion: "v1",
			CreatedAt: roomOpen.Add(-time.Second), RoomOpenedAt: &roomOpen, SessionScheduledEnd: &schedEnd,
		})
		return cErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryInvalidState)

	// 2. Inside 7-day window at Nov 10 19:19 -> accepted.
	seedCommentSource("cmt_1919_ok")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, cErr := h.svc.RegisterHistoryResource(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: "cmt_1919_ok", Kind: contract4spaceus.HistoryResourceKindComment,
			ActorUID: "alice", ContributorUID: "alice", SourceRef: "src/cmt_1919_ok", SourceVersion: "v1",
			CreatedAt: time.Date(2026, 11, 10, 19, 19, 0, 0, time.UTC), RoomOpenedAt: &roomOpen, SessionScheduledEnd: &schedEnd,
		})
		return cErr
	}))

	// 3. Past 7-day window at Nov 10 19:21 -> rejected (AC: pg-comment-window).
	seedCommentSource("cmt_1921_late")
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, cErr := h.svc.RegisterHistoryResource(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: "cmt_1921_late", Kind: contract4spaceus.HistoryResourceKindComment,
			ActorUID: "alice", ContributorUID: "alice", SourceRef: "src/cmt_1921_late", SourceVersion: "v1",
			CreatedAt: time.Date(2026, 11, 10, 19, 21, 0, 0, time.UTC), RoomOpenedAt: &roomOpen, SessionScheduledEnd: &schedEnd,
		})
		return cErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryInvalidState)
}

func TestNativeHistory_OneOpenRequestExactThirtyDayExpiryNoSweepAndContributorOnlyGrantRevoke(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "requests")

	tEarly := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "mgen_a1", "bgen_a1", tEarly, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mgen_b1", "bgen_b1", tEarly, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("charlie", "c_charlie", "mgen_c1", "bgen_c1", tEarly, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	// Alice has 1 older shared + 1 older private; Bob has 1 older shared; Charlie has ONLY 1 older private.
	h.registerContribution("alice_old_shared", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Alice old shared", nil)
	h.registerContribution("alice_old_priv", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityPrivate, "Alice old private", nil)
	h.registerContribution("alice_recent_shared", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Alice recent shared", nil)
	h.registerContribution("bob_old_shared", contract4spaceus.HistoryResourceKindCheckIn, "bob",
		time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Bob old shared", nil)
	h.registerContribution("charlie_old_priv_only", contract4spaceus.HistoryResourceKindCheckIn, "charlie",
		time.Date(2026, 11, 1, 13, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityPrivate, "Charlie private only", nil)

	tAdmitN := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("newcomer", "c_new", "mgen_n1", "bgen_n1", tAdmitN, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	// Requesting older history from Charlie (who has ONLY private items) is refused without leaking private counts.
	err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, ViewerUID: "newcomer", ContributorUID: "charlie", Now: tAdmitN,
		})
		return rErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryInvalidState)

	// Newcomer opens req_a1 to Alice at t0 = 2026-11-15 12:00:00 UTC.
	var reqA1, reqB1 contract4spaceus.HistoryRequest
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		reqA1, rErr = h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "req_a1", ViewerUID: "newcomer", ContributorUID: "alice", Now: tAdmitN,
		})
		return rErr
	}))
	require.Equal(t, tAdmitN.Add(30*24*time.Hour), reqA1.ExpiresAt)

	// Duplicate open request to Alice fails, while concurrent open request to Bob succeeds (AC: pg-one-open-request).
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "req_a_dup", ViewerUID: "newcomer", ContributorUID: "alice", Now: tAdmitN.Add(time.Minute),
		})
		return rErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryInvalidState)

	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		reqB1, rErr = h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "req_b1", ViewerUID: "newcomer", ContributorUID: "bob", Now: tAdmitN.Add(time.Minute),
		})
		return rErr
	}))

	// 1 microsecond BEFORE 30-day expiry: still open in Pending Decisions and blocks duplicate.
	justBeforeExpiry := reqA1.ExpiresAt.Add(-time.Microsecond)
	pendingBefore, err := h.testReadHistoryRequests(context.Background(), db, contract4spaceus.ReadHistoryRequestsQuery{
		SpaceID: h.spaceID, ActorUID: "alice", Role: contract4spaceus.HistoryRequestRoleContributor, Now: justBeforeExpiry,
	})
	require.NoError(t, err)
	require.Len(t, pendingBefore.Requests, 1)
	require.Equal(t, "req_a1", pendingBefore.Requests[0].RequestID)

	// Exact 30-day boundary (t0 + 30*24h) WITH ZERO SWEEP WRITES (AC: pg-unanswered-request-expires):
	atExactExpiry := reqA1.ExpiresAt
	pendingAfter, err := h.testReadHistoryRequests(context.Background(), db, contract4spaceus.ReadHistoryRequestsQuery{
		SpaceID: h.spaceID, ActorUID: "alice", Role: contract4spaceus.HistoryRequestRoleContributor, Now: atExactExpiry,
	})
	require.NoError(t, err)
	require.Empty(t, pendingAfter.Requests, "expired request must disappear from Pending Decisions on-read without a sweep")

	withResolved, err := h.testReadHistoryRequests(context.Background(), db, contract4spaceus.ReadHistoryRequestsQuery{
		SpaceID: h.spaceID, ActorUID: "alice", Role: contract4spaceus.HistoryRequestRoleContributor, IncludeResolved: true, Now: atExactExpiry,
	})
	require.NoError(t, err)
	require.Len(t, withResolved.Requests, 1)
	require.Equal(t, contract4spaceus.HistoryRequestLapsed, withResolved.Requests[0].Status)

	// Newcomer's summary for Alice flips back to HasOpenRequest: false, CanRequest: true on-read!
	histAtExpiry, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", Now: atExactExpiry,
	})
	require.NoError(t, err)
	var aliceSummary contract4spaceus.EarlierHistorySummary
	for _, s := range histAtExpiry.EarlierSummaries {
		if s.ContributorUID == "alice" {
			aliceSummary = s
		}
	}
	require.False(t, aliceSummary.HasOpenRequest)
	require.True(t, aliceSummary.CanRequest)

	// Alice cannot grant an expired request at exact expiry.
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.ResolveHistoryRequest(ctx, tx, contract4spaceus.ResolveHistoryRequestInput{
			SpaceID: h.spaceID, RequestID: "req_a1", ActorUID: "alice", Action: contract4spaceus.HistoryRequestActionGrant, Now: atExactExpiry,
		})
		return rErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryInvalidState)

	// Newcomer can open a fresh request req_a2 at exact expiry; Alice declines; Newcomer opens req_a3.
	var reqA2, reqA3 contract4spaceus.HistoryRequest
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		reqA2, rErr = h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "req_a2", ViewerUID: "newcomer", ContributorUID: "alice", Now: atExactExpiry,
		})
		return rErr
	}))
	require.Equal(t, contract4spaceus.HistoryRequestOpen, reqA2.Status)

	// Non-contributor Bob cannot resolve Alice's request (AC: pg-only-contributor-grants).
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.ResolveHistoryRequest(ctx, tx, contract4spaceus.ResolveHistoryRequestInput{
			SpaceID: h.spaceID, RequestID: "req_a2", ActorUID: "bob", Action: contract4spaceus.HistoryRequestActionGrant, Now: atExactExpiry.Add(time.Minute),
		})
		return rErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)

	// Alice declines req_a2 -> Newcomer re-requests req_a3 -> Alice grants req_a3; Bob also grants req_b1.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.ResolveHistoryRequest(ctx, tx, contract4spaceus.ResolveHistoryRequestInput{
			SpaceID: h.spaceID, RequestID: "req_a2", ActorUID: "alice", Action: contract4spaceus.HistoryRequestActionDecline, Now: atExactExpiry.Add(2 * time.Minute),
		})
		return rErr
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		reqA3, rErr = h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "req_a3", ViewerUID: "newcomer", ContributorUID: "alice", Now: atExactExpiry.Add(3 * time.Minute),
		})
		return rErr
	}))
	var grantResA contract4spaceus.ResolveHistoryRequestResult
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		grantResA, rErr = h.svc.ResolveHistoryRequest(ctx, tx, contract4spaceus.ResolveHistoryRequestInput{
			SpaceID: h.spaceID, RequestID: reqA3.RequestID, ActorUID: "alice", Action: contract4spaceus.HistoryRequestActionGrant, Now: atExactExpiry.Add(4 * time.Minute),
		})
		return rErr
	}))
	require.NotNil(t, grantResA.Grant)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.ResolveHistoryRequest(ctx, tx, contract4spaceus.ResolveHistoryRequestInput{
			SpaceID: h.spaceID, RequestID: reqB1.RequestID, ActorUID: "bob", Action: contract4spaceus.HistoryRequestActionGrant, Now: tAdmitN.Add(5 * time.Minute),
		})
		return rErr
	}))

	// With grant active, Newcomer reads Alice's older shared item, STILL gets ErrHistoryNotFound on Alice's older private item.
	directOldShared, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", ResourceID: "alice_old_shared", Now: atExactExpiry.Add(5 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, directOldShared.Items, 1)

	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", ResourceID: "alice_old_priv", Now: atExactExpiry.Add(5 * time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)

	// Obtain a valid page-1 continuation cursor for Newcomer BEFORE revocation:
	// chronological page 1 returns bob_old_shared (Oct 25), positioning NextCursor
	// right before alice_old_shared (Nov 01) and alice_recent_shared (Nov 14).
	page1, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", PageSize: 1, Now: atExactExpiry.Add(5 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, page1.Items, 1)
	require.Equal(t, "bob_old_shared", page1.Items[0].ResourceID)
	require.NotEmpty(t, page1.NextCursor)

	// Cross-viewer cursor replay and tampered cursor both fail closed.
	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "bob", Cursor: page1.NextCursor, Now: atExactExpiry.Add(5 * time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)

	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", Cursor: page1.NextCursor + "tampered", Now: atExactExpiry.Add(5 * time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)

	// Non-contributor Bob cannot revoke Alice's grant.
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.RevokeHistoryGrant(ctx, tx, contract4spaceus.RevokeHistoryGrantRequest{
			SpaceID: h.spaceID, GrantID: grantResA.Grant.GrantID, ActorUID: "bob", Now: atExactExpiry.Add(6 * time.Minute),
		})
		return rErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)

	// Alice revokes her grant while BOTH Alice and Newcomer remain active members (AC: pg-grant-revocation).
	h.seedDerivedCopy("der_new_alice_old", "alice_old_shared", "alice", "newcomer", "cached old projection")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		revoked, rErr := h.svc.RevokeHistoryGrant(ctx, tx, contract4spaceus.RevokeHistoryGrantRequest{
			SpaceID: h.spaceID, GrantID: grantResA.Grant.GrantID, ActorUID: "alice", Now: atExactExpiry.Add(7 * time.Minute),
		})
		require.NoError(t, rErr)
		require.Equal(t, contract4spaceus.HistoryGrantRevoked, revoked.Status)
		return nil
	}))

	// Derived copy for Newcomer was invalidated on revoke.
	var invalidated dalTestDerivedCopyDbo
	require.True(t, dalrecord.IsNotFound(db.Get(context.Background(),
		dalrecord.NewRecordWithData(h.sourceStore.derivedKey(h.spaceID, "der_new_alice_old"), &invalidated))))

	// Next direct-ID read for alice_old_shared immediately returns ErrHistoryNotFound.
	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", ResourceID: "alice_old_shared", Now: atExactExpiry.Add(8 * time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)

	// Continuation with the pre-revoke cursor re-evaluates authorization in the current session:
	// Alice's revoked older item (Nov 01) reverts to metadata-only EarlierSummaries, while
	// Alice's recent item (Nov 14, inside 7-day window) is still returned!
	page2AfterRevoke, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", Cursor: page1.NextCursor, Now: atExactExpiry.Add(8 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, page2AfterRevoke.Items, 1)
	require.Equal(t, "alice_recent_shared", page2AfterRevoke.Items[0].ResourceID)
	require.Len(t, page2AfterRevoke.EarlierSummaries, 1)
	require.Equal(t, "alice", page2AfterRevoke.EarlierSummaries[0].ContributorUID)
	require.Equal(t, 1, page2AfterRevoke.EarlierSummaries[0].TotalShared)
}

func TestNativeHistory_AtomicDepartureAndRejoinContinuity(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "rejoin")

	tOct := time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "mgen_a1", "bgen_a1", tOct, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("charlie", "c_charlie", "mgen_c1", "bgen_c1", tOct, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	h.registerContribution("alice_oct_shared", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Alice Oct shared", nil)
	h.registerContribution("charlie_oct_shared", contract4spaceus.HistoryResourceKindCheckIn, "charlie",
		time.Date(2026, 10, 21, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Charlie Oct shared", nil)

	// Bob joins Nov 10, contributes 1 shared + 1 private item, receives a grant from Alice, and opens a request to Charlie.
	tBobJoin1 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	bobAdm1 := h.admitMemberAtomically("bob", "c_bob_1", "mgen_b1", "bgen_b1", tBobJoin1, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	h.registerContribution("bob_nov_shared", contract4spaceus.HistoryResourceKindCheckIn, "bob",
		time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Bob Nov shared", nil)
	h.registerContribution("bob_nov_private", contract4spaceus.HistoryResourceKindCheckIn, "bob",
		time.Date(2026, 11, 11, 11, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityPrivate, "Bob Nov private", nil)

	var reqAlice contract4spaceus.HistoryRequest
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		reqAlice, err = h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, ViewerUID: "bob", ContributorUID: "alice", Now: tBobJoin1.Add(time.Hour),
		})
		return err
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "req_bob_charlie", ViewerUID: "bob", ContributorUID: "charlie", Now: tBobJoin1.Add(time.Hour),
		})
		return err
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.ResolveHistoryRequest(ctx, tx, contract4spaceus.ResolveHistoryRequestInput{
			SpaceID: h.spaceID, RequestID: reqAlice.RequestID, ActorUID: "alice", Action: contract4spaceus.HistoryRequestActionGrant, Now: tBobJoin1.Add(2 * time.Hour),
		})
		return err
	}))

	// Bob leaves on Nov 12 atomically (AC: pg-departed-member-loses-read).
	tBobLeave := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	endedAdm, revokedCount := h.departMemberAtomically("bob", "c_bob_1", tBobLeave)
	require.Equal(t, contract4spaceus.HistoryAdmissionEnded, endedAdm.Status)
	require.Equal(t, 1, revokedCount)

	// Departed Bob immediately loses group list & direct reads.
	_, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "bob", Now: tBobLeave.Add(time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrPrivateMembershipForbidden)

	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: "alice_oct_shared", Now: tBobLeave.Add(time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)

	// Charlie's Pending Decisions no longer shows Bob's departed request.
	charliePending, err := h.testReadHistoryRequests(context.Background(), db, contract4spaceus.ReadHistoryRequestsQuery{
		SpaceID: h.spaceID, ActorUID: "charlie", Role: contract4spaceus.HistoryRequestRoleContributor, Now: tBobLeave.Add(time.Minute),
	})
	require.NoError(t, err)
	require.Empty(t, charliePending.Requests)

	// Remaining entitled member Alice retains Bob's surviving shared check-in (never Bob's private check-in).
	aliceReadBobShared, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "alice", ResourceID: "bob_nov_shared", Now: tBobLeave.Add(time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, aliceReadBobShared.Items, 1)

	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "alice", ResourceID: "bob_nov_private", Now: tBobLeave.Add(time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)

	// Ended AdmissionID cannot be revived.
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, bErr := h.svc.BeginHistoryAdmission(ctx, tx, contract4spaceus.BeginHistoryAdmissionRequest{
			SpaceID:              h.spaceID,
			AdmissionID:          bobAdm1.AdmissionID,
			ViewerUID:            "bob",
			ContactID:            "c_bob_2",
			MembershipGeneration: "mgen_b2",
			BindingGeneration:    "bgen_b2",
			AdmittedAt:           time.Date(2027, 1, 15, 10, 0, 0, 0, time.UTC),
		})
		return bErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryInvalidState)

	// Alice posts a recent item on Jan 12, 2027; Bob rejoins on Jan 15, 2027 with fresh generation (AC: pg-rejoin-own-history).
	h.registerContribution("alice_jan12_shared", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2027, 1, 12, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Alice Jan 12 shared", nil)

	tBobRejoin := time.Date(2027, 1, 15, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("bob", "c_bob_2", "mgen_b2", "bgen_b2", tBobRejoin, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	bobRejoinView, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "bob", Now: tBobRejoin.Add(time.Minute),
	})
	require.NoError(t, err)

	var rejoinIDs []string
	for _, it := range bobRejoinView.Items {
		rejoinIDs = append(rejoinIDs, it.ResourceID)
	}
	// Bob sees ALL of Bob's own Nov 2026 surviving shared AND private items + Alice's Jan 12 item (in new 7d window)!
	// Alice's Oct 2026 shared item is NOT in Items (old grant was NOT revived!).
	require.Equal(t, []string{"bob_nov_shared", "bob_nov_private", "alice_jan12_shared"}, rejoinIDs)

	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: "alice_oct_shared", Now: tBobRejoin.Add(time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)
}

func TestNativeHistory_ArchiveRestoreSameIDRecreationPersonalOwnerAndQuarantine(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "lifecycle")

	tJoin := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "mgen_a1", "bgen_a1", tJoin, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.registerContribution("alice_ci_1", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		tJoin.Add(time.Hour), contract4spaceus.HistoryVisibilityShared, "Before archive", nil)

	sysCtx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), h.reservedSystemUID)
	sysPrincipal := &contract4spaceus.VerifySystemPrincipalParams{
		SpaceID:                      h.parentID,
		Gate:                         h.gate,
		ExpectedUserID:               h.reservedSystemUID,
		ContactID:                    h.systemContactID,
		RequiredRole:                 "nh-system",
		ExpectedMembershipGeneration: "mgen-boot-1",
		ExpectedBindingGeneration:    "bgen-boot-1",
	}

	// 1. Archive child group Space: rotates LifecycleEpoch, preserves LineageID, blocks live writes & default group reads.
	archivedSnap, err := h.lifecycleAuth.TransitionChildSpaceStatus(sysCtx, contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID:         h.spaceID,
		TargetStatus:    dbmodels.StatusArchived,
		SystemPrincipal: sysPrincipal,
	})
	require.NoError(t, err)
	require.Equal(t, h.lineageID, archivedSnap.LineageID)
	require.NotEqual(t, h.lifecycleEpoch, archivedSnap.LifecycleEpoch)

	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "alice", Now: tJoin.Add(2 * time.Hour),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)

	_, err = h.testAuthorizeHistoryPublication(context.Background(), db, contract4spaceus.AuthorizeHistoryPublicationRequest{
		SpaceID: h.spaceID, ExpectedLineageID: h.lineageID, AudienceMode: contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
		RecipientUIDs: []string{"alice"}, Resources: []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: "alice_ci_1"}},
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)

	// Restore child group Space: rotates LifecycleEpoch again, preserves LineageID & original history!
	restoredSnap, err := h.lifecycleAuth.TransitionChildSpaceStatus(sysCtx, contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID:         h.spaceID,
		TargetStatus:    dbmodels.StatusActive,
		SystemPrincipal: sysPrincipal,
	})
	require.NoError(t, err)
	require.Equal(t, h.lineageID, restoredSnap.LineageID)
	require.NotEqual(t, archivedSnap.LifecycleEpoch, restoredSnap.LifecycleEpoch)

	afterRestore, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "alice", Now: tJoin.Add(3 * time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, afterRestore.Items, 1)
	require.Equal(t, "alice_ci_1", afterRestore.Items[0].ResourceID)

	aliceAccount := dbo4userus.NewUserEntry("alice")
	require.NoError(t, db.Get(context.Background(), aliceAccount.Record))
	// 2. Legacy migration with verified owner vs ambiguous continuity (NH-02 quarantine-and-retain).
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(
			h.sourceStore.sourceKey(h.spaceID, h.lineageID, "mig_verified_1"),
			&dalTestHistorySourceDbo{
				LineageID: h.lineageID, ResourceID: "mig_verified_1", SourceRef: "legacy/1",
				SourceVersion: "v1", StorageGeneration: "gen_1", Kind: contract4spaceus.HistoryResourceKindCheckIn,
				ContributorUID: "alice", Text: "Migrated verified", VersionCounter: 1,
				AccountContinuityID: aliceAccount.Data.AccountContinuityID, CreatedAt: tJoin.Add(30 * time.Minute), Visibility: contract4spaceus.HistoryVisibilityShared, SourceIdentity: "legacy-doc-001",
			},
		))
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		res, mErr := h.svc.RegisterHistoryResource(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: "mig_verified_1", Kind: contract4spaceus.HistoryResourceKindCheckIn,
			ActorUID: h.reservedSystemUID, SourceRef: "legacy/1", SourceVersion: "v1",
			CreatedAt: tJoin.Add(30 * time.Minute),
			Migration: &contract4spaceus.HistoryMigrationProvenance{
				SystemPrincipal: sysPrincipal,
				SourceIdentity:  "legacy-doc-001",
			},
		})
		require.NoError(t, mErr)
		require.Equal(t, contract4spaceus.HistoryResourceStatusActive, res.Status)
		require.Equal(t, "alice", res.ContributorUID)
		return nil
	}))

	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, "mig_duplicate_other_id"), &dalTestHistorySourceDbo{LineageID: h.lineageID, ResourceID: "mig_duplicate_other_id", SourceRef: "legacy/1", SourceVersion: "v1", StorageGeneration: "gen_1", Kind: contract4spaceus.HistoryResourceKindCheckIn, ContributorUID: "alice", AccountContinuityID: aliceAccount.Data.AccountContinuityID, CreatedAt: tJoin.Add(30 * time.Minute), Visibility: contract4spaceus.HistoryVisibilityShared, SourceIdentity: "legacy-doc-001"}))
	}))
	// Conflicting ResourceID for same SourceIdentity fails closed.
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, mErr := h.svc.RegisterHistoryResource(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: "mig_duplicate_other_id", Kind: contract4spaceus.HistoryResourceKindCheckIn,
			ActorUID: h.reservedSystemUID, SourceRef: "legacy/1", SourceVersion: "v1",
			CreatedAt: tJoin.Add(30 * time.Minute),
			Migration: &contract4spaceus.HistoryMigrationProvenance{
				SystemPrincipal: sysPrincipal,
				SourceIdentity:  "legacy-doc-001",
			},
		})
		return mErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryConflict)

	// Ambiguous continuity retains source bytes, writes quarantined resource, never infers ownership from current member Alice!
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(
			h.sourceStore.sourceKey(h.spaceID, h.lineageID, "mig_ambiguous_1"),
			&dalTestHistorySourceDbo{
				LineageID: h.lineageID, ResourceID: "mig_ambiguous_1", SourceRef: "legacy/ambig_1",
				SourceVersion: "v1", StorageGeneration: "gen_1", Kind: contract4spaceus.HistoryResourceKindCheckIn,
				Text: "Retained ambiguous bytes", VersionCounter: 1,
				CreatedAt: tJoin.Add(40 * time.Minute), Visibility: contract4spaceus.HistoryVisibilityShared, SourceIdentity: "legacy-doc-ambig-1",
			},
		))
	}))
	var quarantinedRes contract4spaceus.HistoryResource
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var qErr error
		quarantinedRes, qErr = h.svc.RegisterHistoryResource(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: "mig_ambiguous_1", Kind: contract4spaceus.HistoryResourceKindCheckIn,
			ActorUID: h.reservedSystemUID, SourceRef: "legacy/ambig_1", SourceVersion: "v1",
			CreatedAt: tJoin.Add(40 * time.Minute),
			Migration: &contract4spaceus.HistoryMigrationProvenance{
				SystemPrincipal:     sysPrincipal,
				SourceIdentity:      "legacy-doc-ambig-1",
				AmbiguousContinuity: true,
			},
		})
		require.ErrorIs(t, qErr, contract4spaceus.ErrHistoryContinuityQuarantined)
		return nil // Commit the quarantine record!
	}))
	require.Equal(t, contract4spaceus.HistoryResourceStatusQuarantined, quarantinedRes.Status)
	require.Empty(t, quarantinedRes.ContributorUID)

	// Source bytes remain retained in storage, while ReadHistory and AuthorizeHistoryPublication deny access.
	var retainedSrc dalTestHistorySourceDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(
		h.sourceStore.sourceKey(h.spaceID, h.lineageID, "mig_ambiguous_1"), &retainedSrc)))
	require.Equal(t, "Retained ambiguous bytes", retainedSrc.Text)

	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "alice", ResourceID: "mig_ambiguous_1", Now: tJoin.Add(4 * time.Hour),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)

	// 3. Same-ID Space recreation: fresh LineageID + LifecycleEpoch never authorizes prior-incarnation history!
	newEpoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	newLineage, err := dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)
	require.NotEqual(t, h.lineageID, newLineage)

	seedPrivateUser(t, db, "stranger_owner")
	recreated := dbo4spaceus.NewSpaceEntryWithDbo(h.spaceID, &dbo4spaceus.SpaceDbo{
		InviteGate:     h.gate,
		LifecycleEpoch: newEpoch,
		LineageID:      newLineage,
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type: coretypes.SpaceTypeGroup, Title: "Recreated Same SpaceID",
			Status: dbmodels.StatusActive, ParentSpaceID: string(h.parentID),
		},
		WithUserIDs: dbmodels.WithUserIDs{UserIDs: []string{"stranger_owner"}},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: tJoin.Add(24 * time.Hour)},
			CreatedByField: with.CreatedByField{CreatedBy: "stranger_owner"},
		},
	})
	recreatedOwner := dbo4userus.NewUserEntry("stranger_owner")
	require.NoError(t, db.Get(context.Background(), recreatedOwner.Record))
	recreated.Data.CreatedByAccountContinuityID = recreatedOwner.Data.AccountContinuityID
	recreated.Data.CountryID = with.UnknownCountryID
	recreated.Data.IncreaseVersion(tJoin.Add(24*time.Hour), "stranger_owner")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, recreated.Record)
	}))

	h.lineageID = newLineage
	h.lifecycleEpoch = newEpoch
	h.admitMemberAtomically("stranger_owner", "c_stranger", "mgen_str1", "bgen_str1", tJoin.Add(24*time.Hour),
		contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	// Stranger in recreated Space at reused SpaceID gets ErrHistoryNotFound on old ResourceID and empty page!
	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "stranger_owner", ResourceID: "alice_ci_1", Now: tJoin.Add(25 * time.Hour),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)

	strangerList, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "stranger_owner", Now: tJoin.Add(25 * time.Hour),
	})
	require.NoError(t, err)
	require.Empty(t, strangerList.Items)

	// 4. Personal Space archive -> restore preserves original personal owner reads and blocks non-owner.
	pEpoch, _ := dbo4spaceus.NewSpaceLifecycleEpoch()
	pLineage, _ := dbo4spaceus.NewSpaceLineageID()
	personalID := coretypes.SpaceID("personal_hist_1")
	pSpace := dbo4spaceus.NewSpaceEntryWithDbo(personalID, &dbo4spaceus.SpaceDbo{
		SpaceBrief:     dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypePersonal, Title: "Personal", Status: dbmodels.StatusActive},
		LifecycleEpoch: pEpoch,
		LineageID:      pLineage,
		WithUserIDs:    dbmodels.WithUserIDs{UserIDs: []string{"p_owner"}},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: tJoin},
			CreatedByField: with.CreatedByField{CreatedBy: "p_owner"},
		},
	})
	pSpace.Data.CountryID = with.UnknownCountryID
	pSpace.Data.IncreaseVersion(tJoin, "p_owner")

	pOwner := dbo4userus.NewUserEntry("p_owner")
	pOwner.Data.AccountContinuityID, err = dbo4userus.NewAccountContinuityID()
	require.NoError(t, err)
	pSpace.Data.CreatedByAccountContinuityID = pOwner.Data.AccountContinuityID
	pOwner.Data.Type = briefs4contactus.ContactTypePerson
	pOwner.Data.Status = dbmodels.StatusActive
	pOwner.Data.Gender, pOwner.Data.AgeGroup = dbmodels.GenderUnknown, dbmodels.AgeGroupAdult
	pOwner.Data.Names = &person.NameFields{FirstName: "POwner"}
	pOwner.Data.CountryID = with.UnknownCountryID
	pOwner.Data.CreatedAt, pOwner.Data.CreatedBy = tJoin, "p_owner"
	pOwner.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}}
	pOwner.Data.SetSpaceBrief(personalID, &dbo4userus.UserSpaceBrief{
		SpaceBrief: pSpace.Data.SpaceBrief, UserContactID: "c_p_owner", Roles: []string{const4contactus.SpaceMemberRoleOwner},
	})

	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, pSpace.Record); err != nil {
			return err
		}
		if err := tx.Set(ctx, pOwner.Record); err != nil {
			return err
		}
		return tx.Set(ctx, dalrecord.NewRecordWithData(
			h.sourceStore.sourceKey(personalID, pLineage, "personal_ci_1"),
			&dalTestHistorySourceDbo{
				LineageID: pLineage, ResourceID: "personal_ci_1", SourceRef: "src/personal_ci_1",
				SourceVersion: "v1", StorageGeneration: "gen_1", Kind: contract4spaceus.HistoryResourceKindCheckIn,
				ContributorUID: "p_owner", Text: "My personal check-in", VersionCounter: 1,
				AccountContinuityID: pOwner.Data.AccountContinuityID, CreatedAt: tJoin, Visibility: contract4spaceus.HistoryVisibilityPrivate,
			},
		))
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.RegisterHistoryResource(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{
			SpaceID: personalID, ResourceID: "personal_ci_1", Kind: contract4spaceus.HistoryResourceKindCheckIn,
			ActorUID: "p_owner", ContributorUID: "p_owner", SourceRef: "src/personal_ci_1", SourceVersion: "v1",
			CreatedAt: tJoin, InitialVisibility: contract4spaceus.HistoryVisibilityPrivate,
		})
		return rErr
	}))

	rootLifecycle := NewRootSpaceLifecycleAuthority()
	pCtx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "p_owner")
	_, err = rootLifecycle.TransitionRootSpaceStatus(pCtx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: personalID, TargetStatus: dbmodels.StatusArchived,
	})
	require.NoError(t, err)
	_, err = rootLifecycle.TransitionRootSpaceStatus(pCtx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: personalID, TargetStatus: dbmodels.StatusActive,
	})
	require.NoError(t, err)

	pRead, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: personalID, ViewerUID: "p_owner", Mode: contract4spaceus.HistoryReadModePersonalOwner,
	})
	require.NoError(t, err)
	require.Len(t, pRead.Items, 1)
	require.Equal(t, "personal_ci_1", pRead.Items[0].ResourceID)

	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: personalID, ViewerUID: "stranger_owner", Mode: contract4spaceus.HistoryReadModePersonalOwner, ResourceID: "personal_ci_1",
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)
}

func TestNativeHistory_PublicationProofOwnerDeleteContributorErasureAndMemoryRetryContract(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "cleanup")

	tJoin := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "mgen_a1", "bgen_a1", tJoin, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mgen_b1", "bgen_b1", tJoin, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	tNewcomer := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("newcomer", "c_new", "mgen_n1", "bgen_n1", tNewcomer, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	// 1. Broad Space publication of windowed/gated group history is refused; staging/stale source is refused.
	delTarget := h.registerContribution("ci_to_delete", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Will be deleted by owner", nil)

	_, err := h.testAuthorizeHistoryPublication(context.Background(), db, contract4spaceus.AuthorizeHistoryPublicationRequest{
		SpaceID:           h.spaceID,
		ExpectedLineageID: h.lineageID,
		AudienceMode:      contract4spaceus.HistoryPublicationAudienceBroadSpace,
		Resources:         []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: delTarget.ResourceID}},
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)

	_, err = h.testAuthorizeHistoryPublication(context.Background(), db, contract4spaceus.AuthorizeHistoryPublicationRequest{
		SpaceID:           h.spaceID,
		ExpectedLineageID: h.lineageID,
		AudienceMode:      contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
		RecipientUIDs:     []string{"alice", "bob"},
		Resources: []contract4spaceus.HistoryPublicationResourceExpectation{{
			ResourceID:         delTarget.ResourceID,
			ExpectedStorageGen: "wrong_gen",
		}},
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)

	// 2. DeleteHistoryResource: permanent tombstone + resumable bounded cleanup (AC: pg-delete-contribution).
	h.seedDerivedCopy("del_copy_1", delTarget.ResourceID, "alice", "bob", "copy 1")
	h.seedDerivedCopy("del_copy_2", delTarget.ResourceID, "alice", "newcomer", "copy 2")
	h.seedDerivedCopy("del_copy_3", delTarget.ResourceID, "alice", "alice", "copy 3")

	// Non-owner Bob cannot delete Alice's contribution.
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, dErr := h.svc.DeleteHistoryResource(ctx, tx, contract4spaceus.DeleteHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: delTarget.ResourceID, ActorUID: "bob", Now: tNewcomer.Add(time.Minute),
		})
		return dErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)

	// Batch 1 (CleanupBatchLimit: 2): tombstones immediately, deletes source + 2 copies, leaves 1 remaining -> CleanupComplete: false!
	var delRes1 contract4spaceus.DeleteHistoryResourceResult
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var dErr error
		delRes1, dErr = h.svc.DeleteHistoryResource(ctx, tx, contract4spaceus.DeleteHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: delTarget.ResourceID, ActorUID: "alice", CleanupBatchLimit: 2, Now: tNewcomer.Add(2 * time.Minute),
		})
		return dErr
	}))
	require.True(t, delRes1.Tombstoned)
	require.False(t, delRes1.CleanupComplete)
	require.Equal(t, 1, delRes1.RemainingCleanupCount)

	// Immediately after tombstone: Alice, Bob, and Newcomer ALL see nothing (ErrHistoryNotFound, no placeholder!).
	for _, viewer := range []string{"alice", "bob", "newcomer"} {
		_, rErr := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
			SpaceID: h.spaceID, ViewerUID: viewer, ResourceID: delTarget.ResourceID, Now: tNewcomer.Add(3 * time.Minute),
		})
		require.ErrorIs(t, rErr, contract4spaceus.ErrHistoryNotFound)
	}

	// Tombstone blocks resurrection via RegisterHistoryResource and blocks AuthorizeHistoryPublication.
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, regErr := h.svc.RegisterHistoryResource(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: delTarget.ResourceID, Kind: contract4spaceus.HistoryResourceKindCheckIn,
			ActorUID: "alice", ContributorUID: "alice", SourceRef: "src/ci_to_delete", SourceVersion: "v1",
			CreatedAt: delTarget.CreatedAt,
		})
		return regErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryConflict)

	_, err = h.testAuthorizeHistoryPublication(context.Background(), db, contract4spaceus.AuthorizeHistoryPublicationRequest{
		SpaceID: h.spaceID, ExpectedLineageID: h.lineageID, AudienceMode: contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
		RecipientUIDs: []string{"alice"}, Resources: []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: delTarget.ResourceID}},
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)

	// Batch 2 completes remaining derived copy cleanup -> CleanupComplete: true!
	var delRes2 contract4spaceus.DeleteHistoryResourceResult
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var dErr error
		delRes2, dErr = h.svc.DeleteHistoryResource(ctx, tx, contract4spaceus.DeleteHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: delTarget.ResourceID, ActorUID: "alice", CleanupBatchLimit: 2, Now: tNewcomer.Add(4 * time.Minute),
		})
		return dErr
	}))
	require.True(t, delRes2.CleanupComplete)
	require.Equal(t, 0, delRes2.RemainingCleanupCount)

	// 3. EraseHistoryContributor across bounded batches (AC: pg-erasure-removes-comments):
	// Seed Alice with 1 older check-in, 1 recent check-in, 1 recent session comment,
	// 1 line in a saved session summary (authored by bob), 1 active grant to newcomer, 1 open request from bob (if applicable), and 2 derived copies.
	h.registerContribution("alice_erase_old_ci", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Alice old check-in", nil)
	h.registerContribution("alice_erase_recent_ci", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Alice recent check-in secret text", nil)
	h.registerContribution("alice_erase_comment", contract4spaceus.HistoryResourceKindComment, "alice",
		time.Date(2026, 11, 14, 13, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Alice session comment", nil)
	h.registerContribution("session_summary_1", contract4spaceus.HistoryResourceKindSummary, "bob",
		time.Date(2026, 11, 14, 14, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Session summary",
		map[string]string{
			"alice": "Alice committed to 3 workouts",
			"bob":   "Bob committed to shipping T08",
		})
	h.seedDerivedCopy("erase_der_1", "alice_erase_recent_ci", "alice", "bob", "derived 1")
	h.seedDerivedCopy("erase_der_2", "alice_erase_comment", "alice", "bob", "derived 2")

	// Newcomer requests older history from Alice ( stays open to test request closure on erasure );
	// also admit viewer "dave" who gets a grant from Alice to test grant revocation on erasure.
	h.admitMemberAtomically("dave", "c_dave", "mgen_d1", "bgen_d1", tNewcomer, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	var daveReq contract4spaceus.HistoryRequest
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "req_new_erase", ViewerUID: "newcomer", ContributorUID: "alice", Now: tNewcomer.Add(5 * time.Minute),
		})
		return rErr
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		daveReq, rErr = h.svc.RequestHistoryAccess(ctx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "req_dave_erase", ViewerUID: "dave", ContributorUID: "alice", Now: tNewcomer.Add(5 * time.Minute),
		})
		return rErr
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.ResolveHistoryRequest(ctx, tx, contract4spaceus.ResolveHistoryRequestInput{
			SpaceID: h.spaceID, RequestID: daveReq.RequestID, ActorUID: "alice", Action: contract4spaceus.HistoryRequestActionGrant, Now: tNewcomer.Add(6 * time.Minute),
		})
		return rErr
	}))

	// Non-contributor Bob cannot erase Alice.
	err = runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, eErr := h.svc.EraseHistoryContributor(ctx, tx, contract4spaceus.EraseHistoryContributorRequest{
			SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "bob", BatchLimit: 1, Now: tNewcomer.Add(7 * time.Minute),
		})
		return eErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryForbidden)

	// Run EraseHistoryContributor with BatchLimit: 1 across bounded steps until Complete == true.
	var steps []contract4spaceus.EraseHistoryContributorResult
	for step := 0; step < 6; step++ {
		var res contract4spaceus.EraseHistoryContributorResult
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			var eErr error
			res, eErr = h.svc.EraseHistoryContributor(ctx, tx, contract4spaceus.EraseHistoryContributorRequest{
				SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", BatchLimit: 1,
				Now: tNewcomer.Add(time.Duration(8+step) * time.Minute),
			})
			return eErr
		}))
		steps = append(steps, res)
		if res.Complete {
			break
		}
	}
	require.GreaterOrEqual(t, len(steps), 2, "BatchLimit: 1 must require multiple bounded steps and report Complete: false while copies remain")
	require.False(t, steps[0].Complete)
	require.Greater(t, steps[0].RemainingCleanupCount, 0)
	require.True(t, steps[len(steps)-1].Complete)
	require.Equal(t, 0, steps[len(steps)-1].RemainingCleanupCount)

	// Verify post-erasure read for Newcomer:
	// - alice_erase_comment is completely absent!
	// - alice_erase_recent_ci renders ONLY content-free "Removed by its author" placeholder with scrubbed contributor PII & nil payload!
	// - session_summary_1 still renders with Alice's line scrubbed and Bob's line intact!
	// - EarlierSummaries has ZERO entries for Alice!
	postErase, err := h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", Now: tNewcomer.Add(20 * time.Minute),
	})
	require.NoError(t, err)
	require.Empty(t, postErase.EarlierSummaries)

	viewsByID := make(map[string]contract4spaceus.HistoryItemView)
	for _, it := range postErase.Items {
		viewsByID[it.ResourceID] = it
	}
	require.NotContains(t, viewsByID, "alice_erase_comment")
	require.Contains(t, viewsByID, "alice_erase_recent_ci")
	slotPlaceholder := viewsByID["alice_erase_recent_ci"]
	require.True(t, slotPlaceholder.ErasedPlaceholder)
	require.Equal(t, contract4spaceus.ErasedContributorPlaceholderText, slotPlaceholder.PlaceholderText)
	require.Empty(t, slotPlaceholder.ContributorUID)
	require.Empty(t, slotPlaceholder.ContributorContactID)
	require.Nil(t, slotPlaceholder.SourcePayload)
	require.False(t, strings.Contains(fmt.Sprintf("%+v", slotPlaceholder), "secret text"))

	require.Contains(t, viewsByID, "session_summary_1")
	sumPayload := viewsByID["session_summary_1"].SourcePayload.(map[string]any)
	sumLines := sumPayload["summaryLines"].(map[string]string)
	require.NotContains(t, sumLines, "alice")
	require.Equal(t, "Bob committed to shipping T08", sumLines["bob"])

	// Direct-ID read on erased comment returns ErrHistoryNotFound.
	_, err = h.testReadHistory(context.Background(), db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: "alice_erase_comment", Now: tNewcomer.Add(20 * time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)

	// 4. Deterministic in-memory retry contract proof (explicitly NOT claiming Firestore MVCC;
	// real backend contention retry is proved in TestNativeHistoryFirestoreEmulatorConflictRetryRevocation).
	bobItem := h.registerContribution("bob_retry_ci", contract4spaceus.HistoryResourceKindCheckIn, "bob",
		time.Date(2026, 11, 14, 16, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Bob shared before retry", nil)

	attempts := 0
	var attemptProofs []bool
	retryErr := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		attempts++
		proof, pErr := h.testAuthorizeHistoryPublication(ctx, tx, contract4spaceus.AuthorizeHistoryPublicationRequest{
			SpaceID:           h.spaceID,
			ExpectedLineageID: h.lineageID,
			AudienceMode:      contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
			RecipientUIDs:     []string{"bob", "newcomer"},
			Resources:         []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: bobItem.ResourceID}},
			Now:               tNewcomer.Add(25 * time.Minute),
		})
		if attempts == 1 {
			require.NoError(t, pErr)
			attemptProofs = append(attemptProofs, proof.IsVerifiedByCore())
			// Simulate an intervening committed visibility flip to private before retry attempt 2 runs.
			require.NoError(t, runOrderedRW(t, db, func(innerCtx context.Context, innerTx dal.ReadwriteTransaction) error {
				_, vErr := h.svc.SetItemVisibility(innerCtx, innerTx, contract4spaceus.SetHistoryVisibilityRequest{
					SpaceID: h.spaceID, ResourceID: bobItem.ResourceID, ActorUID: "bob",
					TargetVisibility: contract4spaceus.HistoryVisibilityPrivate, Now: tNewcomer.Add(26 * time.Minute),
				})
				return vErr
			}))
			// Re-run inside a fresh transaction session to verify service never caches stale allow state across retries.
			return db.RunReadwriteTransaction(context.Background(), func(retryCtx context.Context, retryTx dal.ReadwriteTransaction) error {
				attempts++
				_, retryPErr := h.testAuthorizeHistoryPublication(retryCtx, retryTx, contract4spaceus.AuthorizeHistoryPublicationRequest{
					SpaceID:           h.spaceID,
					ExpectedLineageID: h.lineageID,
					AudienceMode:      contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
					RecipientUIDs:     []string{"bob", "newcomer"},
					Resources:         []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: bobItem.ResourceID}},
					Now:               tNewcomer.Add(27 * time.Minute),
				})
				return retryPErr
			})
		}
		return pErr
	})
	require.Equal(t, 2, attempts)
	require.Equal(t, []bool{true}, attemptProofs)
	require.ErrorIs(t, retryErr, contract4spaceus.ErrHistoryForbidden)
}

// Test callers start a real native transaction when they hold a DB handle.
func (h *historyTestHarness) testReadHistory(ctx context.Context, session dal.ReadSession, r contract4spaceus.ReadHistoryRequest) (out contract4spaceus.ReadHistoryResult, err error) {
	if tx, ok := session.(dal.ReadTransaction); ok {
		return h.svc.ReadHistory(ctx, tx, r)
	}
	db, ok := session.(dal.DB)
	if !ok {
		return out, contract4spaceus.ErrHistoryUnauthorized
	}
	err = db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		out, err = h.svc.ReadHistory(ctx, tx, r)
		return err
	})
	return
}
func (h *historyTestHarness) testReadHistoryRequests(ctx context.Context, session dal.ReadSession, r contract4spaceus.ReadHistoryRequestsQuery) (out contract4spaceus.ReadHistoryRequestsResult, err error) {
	if tx, ok := session.(dal.ReadTransaction); ok {
		return h.svc.ReadHistoryRequests(ctx, tx, r)
	}
	db, ok := session.(dal.DB)
	if !ok {
		return out, contract4spaceus.ErrHistoryUnauthorized
	}
	err = db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		out, err = h.svc.ReadHistoryRequests(ctx, tx, r)
		return err
	})
	return
}
func (h *historyTestHarness) testAuthorizeHistoryPublication(ctx context.Context, session dal.ReadSession, r contract4spaceus.AuthorizeHistoryPublicationRequest) (out contract4spaceus.HistoryPublicationProof, err error) {
	worker := func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if r.ExpectedLifecycleEpoch == "" {
			r.ExpectedLifecycleEpoch = h.lifecycleEpoch
		}
		if r.ExpectedLineageID == "" {
			r.ExpectedLineageID = h.lineageID
		}
		// These fixtures obtain the content version before requesting authorization.
		// Tests of missing provenance call the production method directly.
		for i, e := range r.Resources {
			if e.ExpectedSourceRef != "" {
				continue
			}
			var res dbo4spaceus.HistoryResourceDbo
			rec := dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(r.SpaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, e.ResourceID), &res)
			if err := tx.Get(ctx, rec); err != nil {
				return err
			}
			src, err := h.sourceStore.ReadSourceVersionInSession(ctx, tx, r.SpaceID, h.lineageID, e.ResourceID, res.SourceRef)
			if err != nil {
				return contract4spaceus.ErrHistoryStaleAuthority
			}
			if e.ExpectedSourceRef == "" {
				e.ExpectedSourceRef = res.SourceRef
			}
			if e.ExpectedSourceVersion == "" {
				e.ExpectedSourceVersion = res.SourceVersion
			}
			if e.ExpectedStorageGen == "" {
				e.ExpectedStorageGen = src.StorageGeneration
			}
			if e.ExpectedAuthorityVersion == 0 {
				e.ExpectedAuthorityVersion = res.AuthorityVersion
			}
			r.Resources[i] = e
		}
		out, err = h.svc.AuthorizeHistoryPublication(ctx, tx, r)
		return err
	}
	if tx, ok := session.(dal.ReadwriteTransaction); ok {
		err = worker(ctx, tx)
		return
	}
	db, ok := session.(dal.DB)
	if !ok {
		return out, contract4spaceus.ErrHistoryUnauthorized
	}
	err = db.RunReadwriteTransaction(ctx, worker)
	return
}
