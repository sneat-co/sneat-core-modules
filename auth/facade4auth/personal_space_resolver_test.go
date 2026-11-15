// Copyright 2026 Sneat.co
package facade4auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
)

type personalFaultDB struct {
	dal.DB
	readonlyErr      error
	insertErr        error
	corruptUser      bool
	corruptReadSpace bool
}

func (d personalFaultDB) RunReadonlyTransaction(ctx context.Context, worker dal.ROTxWorker, opts ...dal.TransactionOption) error {
	if d.readonlyErr != nil {
		return d.readonlyErr
	}
	return d.DB.RunReadonlyTransaction(ctx, func(c context.Context, tx dal.ReadTransaction) error {
		return worker(c, personalFaultReadTx{ReadTransaction: tx, corruptSpace: d.corruptReadSpace})
	}, opts...)
}

type personalFaultReadTx struct {
	dal.ReadTransaction
	corruptSpace bool
}

func (tx personalFaultReadTx) Get(ctx context.Context, rec record.Record) error {
	if err := tx.ReadTransaction.Get(ctx, rec); err != nil {
		return err
	}
	if tx.corruptSpace {
		if space, ok := rec.Data().(*dbo4spaceus.SpaceDbo); ok {
			space.CreatedBy = "other-user"
		}
	}
	return nil
}

func (d personalFaultDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return worker(c, personalFaultTx{ReadwriteTransaction: tx, insertErr: d.insertErr, corruptUser: d.corruptUser})
	}, opts...)
}

type personalFaultTx struct {
	dal.ReadwriteTransaction
	insertErr   error
	corruptUser bool
}

func (tx personalFaultTx) Get(ctx context.Context, rec record.Record) error {
	if err := tx.ReadwriteTransaction.Get(ctx, rec); err != nil {
		return err
	}
	if tx.corruptUser {
		if user, ok := rec.Data().(*dbo4userus.UserDbo); ok {
			for id := range user.Spaces {
				user.Spaces[id] = nil
				break
			}
		}
	}
	return nil
}

func (tx personalFaultTx) InsertMulti(ctx context.Context, records []record.Record, opts ...dal.InsertOption) error {
	if tx.insertErr != nil {
		return tx.insertErr
	}
	return tx.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

type failedPersonalContactContributor struct{}

func (failedPersonalContactContributor) BuildSpaceCreationRecords(coretypes.SpaceID, string, briefs4contactus.ContactBrief, time.Time, string) ([]record.Record, error) {
	return nil, errors.New("contact records unavailable")
}

func TestResolvePersonalSpacePasswordWithoutDisplayName(t *testing.T) {
	ctx, db, bootstrap := personalResolverFixture(t)
	bootstrap.AuthAccount = appuser.AccountKey{Provider: "password", ID: "password@example.test"}
	sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{
			AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: ctx.User().GetUserID(), ProviderID: "firebase", Email: "password@example.test"},
			ProviderUserInfo:     []*sneatauth.AuthProviderUserInfo{{UID: "password@example.test", ProviderID: "password", Email: "password@example.test"}},
			EmailVerified:        true,
		}, nil
	}
	id, err := ResolvePersonalSpace(ctx, bootstrap)
	if err != nil || id == "" {
		t.Fatalf("password identity: %q %v", id, err)
	}
	user, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID())
	if err != nil || user.Data.Title != "password@example.test" {
		t.Fatalf("empty display name: title=%q err=%v", user.Data.Title, err)
	}
}

func TestPreparePersonalBootstrapDirectProviderPrincipal(t *testing.T) {
	ctx, _, bootstrap := personalResolverFixture(t)
	bootstrap.AuthAccount = appuser.AccountKey{Provider: "google.com", ID: ctx.User().GetUserID()}
	sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
			UID: ctx.User().GetUserID(), ProviderID: "google.com", Email: "direct@example.test",
		}}, nil
	}
	_, dto, err := preparePersonalBootstrap(ctx, ctx.User().GetUserID(), bootstrap)
	if err != nil || dto.AuthAccount != bootstrap.AuthAccount {
		t.Fatalf("direct provider proof: dto=%+v err=%v", dto, err)
	}
}

func TestResolvePersonalSpaceFaultsRollbackAndRefuse(t *testing.T) {
	t.Run("new_user_creation_failure", func(t *testing.T) {
		ctx, db, bootstrap := personalResolverFixture(t)
		facade4spaceus.RegisterContactusSpaceContributor(failedPersonalContactContributor{})
		defer facade4spaceus.RegisterContactusSpaceContributor(fakeContactusSpaceContributor{})
		if id, err := ResolvePersonalSpace(ctx, bootstrap); err == nil || id != "" {
			t.Fatalf("failed creation accepted: %q %v", id, err)
		}
		if _, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID()); err == nil {
			t.Fatal("failed creation persisted user")
		}
	})
	t.Run("existing_user_creation_failure", func(t *testing.T) {
		ctx, db, bootstrap := personalResolverFixture(t)
		if _, err := CreateUserRecords(ctx, dto4auth.DataToCreateUser{AuthAccount: bootstrap.AuthAccount, Email: "resolver@example.test", RemoteClient: bootstrap.RemoteClient}, false); err != nil {
			t.Fatal(err)
		}
		facade4spaceus.RegisterContactusSpaceContributor(failedPersonalContactContributor{})
		defer facade4spaceus.RegisterContactusSpaceContributor(fakeContactusSpaceContributor{})
		if id, err := ResolvePersonalSpace(ctx, nil); err == nil || id != "" {
			t.Fatalf("failed personal creation accepted: %q %v", id, err)
		}
		user, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID())
		if err != nil || len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)) != 0 {
			t.Fatalf("partial personal creation: user=%+v err=%v", user.Data, err)
		}
	})
	t.Run("insert_failure", func(t *testing.T) {
		ctx, db, bootstrap := personalResolverFixture(t)
		faultCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, personalFaultDB{DB: db, insertErr: errors.New("fake insert failure")}), ctx.User().GetUserID())
		if id, err := ResolvePersonalSpace(faultCtx, bootstrap); err == nil || id != "" {
			t.Fatalf("failed insert accepted: %q %v", id, err)
		}
		if _, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID()); err == nil {
			t.Fatal("failed insert persisted user")
		}
	})
	t.Run("existing_personal_insert_failure", func(t *testing.T) {
		ctx, db, bootstrap := personalResolverFixture(t)
		if _, err := CreateUserRecords(ctx, dto4auth.DataToCreateUser{AuthAccount: bootstrap.AuthAccount, Email: "resolver@example.test", RemoteClient: bootstrap.RemoteClient}, false); err != nil {
			t.Fatal(err)
		}
		faultCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, personalFaultDB{DB: db, insertErr: errors.New("fake personal insert failure")}), ctx.User().GetUserID())
		if id, err := ResolvePersonalSpace(faultCtx, nil); err == nil || id != "" {
			t.Fatalf("failed personal insert accepted: %q %v", id, err)
		}
		user, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID())
		if err != nil || len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)) != 0 {
			t.Fatalf("partial insert: user=%+v err=%v", user.Data, err)
		}
	})
	t.Run("stored_nil_brief_preworker_validation", func(t *testing.T) {
		ctx, db, _ := resolvedPersonalFixture(t)
		faultCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, personalFaultDB{DB: db, corruptUser: true}), ctx.User().GetUserID())
		if id, err := ResolvePersonalSpace(faultCtx, nil); err == nil || id != "" ||
			// The error names the failing field only; the validator's detail stays out of it (issue #394).
			!strings.Contains(err.Error(), "user record loaded from DB is not valid") || !strings.Contains(err.Error(), "fields=[spaces]") {
			t.Fatalf("malformed stored user did not fail before worker: %q %v", id, err)
		}
	})
	t.Run("postcommit_read_failure", func(t *testing.T) {
		ctx, db, id := resolvedPersonalFixture(t)
		faultCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, personalFaultDB{DB: db, readonlyErr: errors.New("fake verifier read failure")}), ctx.User().GetUserID())
		if got, err := ResolvePersonalSpace(faultCtx, nil); err == nil || got != "" {
			t.Fatalf("failed verification accepted: %q %v want refusal of %q", got, err, id)
		}
	})
	t.Run("postcommit_corrupted_owner", func(t *testing.T) {
		ctx, db, id := resolvedPersonalFixture(t)
		faultCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, personalFaultDB{DB: db, corruptReadSpace: true}), ctx.User().GetUserID())
		if got, err := ResolvePersonalSpace(faultCtx, nil); err == nil || got != "" {
			t.Fatalf("corrupted postcommit owner accepted: %q %v want refusal of %q", got, err, id)
		}
	})
	t.Run("posttransaction_db_unavailable", func(t *testing.T) {
		ctx, db, _ := resolvedPersonalFixture(t)
		calls := 0
		providerCtx := facade.WithSneatDBProvider(ctx, func(context.Context) (dal.DB, error) {
			calls++
			if calls == 1 {
				return db, nil
			}
			return nil, errors.New("fake DB unavailable")
		})
		faultCtx := facade.NewContextWithUserID(providerCtx, ctx.User().GetUserID())
		if id, err := ResolvePersonalSpace(faultCtx, nil); err == nil || id != "" {
			t.Fatalf("DB unavailability accepted: %q %v calls=%d", id, err, calls)
		}
	})
}

func resolvedPersonalFixture(t *testing.T) (facade.ContextWithUser, dal.DB, coretypes.SpaceID) {
	t.Helper()
	ctx, db, bootstrap := personalResolverFixture(t)
	id, err := ResolvePersonalSpace(ctx, bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, db, id
}

func mutatePersonalFixture(t *testing.T, ctx facade.ContextWithUser, db dal.DB, id coretypes.SpaceID, userMutate func(*dbo4userus.UserDbo), spaceMutate func(*dbo4spaceus.SpaceDbo)) {
	t.Helper()
	if userMutate != nil {
		user := dbo4userus.NewUserEntry(ctx.User().GetUserID())
		if err := db.Get(ctx, user.Record); err != nil {
			t.Fatal(err)
		}
		userMutate(user.Data)
		if err := db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(c, user.Record) }); err != nil {
			t.Fatal(err)
		}
	}
	if spaceMutate != nil {
		space := dbo4spaceus.NewSpaceEntry(id)
		if err := db.Get(ctx, space.Record); err != nil {
			t.Fatal(err)
		}
		spaceMutate(space.Data)
		if err := db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(c, space.Record) }); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolvePersonalSpaceCurrentAuthorityAndLegacy(t *testing.T) {
	ctx, db, id := resolvedPersonalFixture(t)
	got, err := ResolvePersonalSpace(ctx, nil)
	if err != nil || got != id {
		t.Fatalf("current authority: %q %v", got, err)
	}
	mutatePersonalFixture(t, ctx, db, id, func(user *dbo4userus.UserDbo) { user.Spaces[string(id)].Type = "private" }, func(space *dbo4spaceus.SpaceDbo) { space.Type = "private" })
	got, err = ResolvePersonalSpace(ctx, nil)
	if err != nil || got != id {
		t.Fatalf("legacy private authority: %q %v", got, err)
	}
}

func TestResolvePersonalSpaceRefusesStaleAuthority(t *testing.T) {
	for _, tc := range []struct {
		name  string
		user  func(*dbo4userus.UserDbo, coretypes.SpaceID)
		space func(*dbo4spaceus.SpaceDbo)
	}{
		{name: "merged_tombstone", user: func(u *dbo4userus.UserDbo, _ coretypes.SpaceID) { u.MergedIntoUserID = "winner" }},
		{name: "duplicate_personal", user: func(u *dbo4userus.UserDbo, id coretypes.SpaceID) {
			b := *u.Spaces[string(id)]
			u.Spaces["spduplicate"] = &b
			u.SpaceIDs = append(u.SpaceIDs, "spduplicate")
		}},
		{name: "revoked_role", user: func(u *dbo4userus.UserDbo, id coretypes.SpaceID) { u.Spaces[string(id)].Roles = []string{"member"} }},
		{name: "inactive_space", space: func(s *dbo4spaceus.SpaceDbo) { s.Status = "archived" }},
		{name: "foreign_creator", space: func(s *dbo4spaceus.SpaceDbo) { s.CreatedBy = "other-user" }},
		{name: "removed_membership", space: func(s *dbo4spaceus.SpaceDbo) { s.UserIDs = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, db, id := resolvedPersonalFixture(t)
			var um func(*dbo4userus.UserDbo)
			if tc.user != nil {
				um = func(u *dbo4userus.UserDbo) { tc.user(u, id) }
			}
			mutatePersonalFixture(t, ctx, db, id, um, tc.space)
			if got, err := ResolvePersonalSpace(ctx, nil); err == nil || got != "" {
				t.Fatalf("stale authority accepted: %q %v", got, err)
			}
		})
	}
}

func TestResolvePersonalSpaceRejectsOrphanRequestID(t *testing.T) {
	ctx, db, bootstrap := personalResolverFixture(t)
	_, err := CreateUserRecords(ctx, dto4auth.DataToCreateUser{AuthAccount: bootstrap.AuthAccount, Email: "resolver@example.test", RemoteClient: bootstrap.RemoteClient}, false)
	if err != nil {
		t.Fatal(err)
	}
	original, err := facade4spaceus.CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypePersonal})
	if err != nil {
		t.Fatal(err)
	}
	oldID := original.Space.ID
	mutatePersonalFixture(t, ctx, db, oldID, func(u *dbo4userus.UserDbo) {
		delete(u.Spaces, string(oldID))
		for i, s := range u.SpaceIDs {
			if s == string(oldID) {
				u.SpaceIDs = append(u.SpaceIDs[:i], u.SpaceIDs[i+1:]...)
				break
			}
		}
	}, nil)
	sum := sha256.Sum256([]byte(ctx.User().GetUserID() + "\x00" + personalSpaceRequestID))
	id := coretypes.SpaceID("sp" + hex.EncodeToString(sum[:10]))
	space := dbo4spaceus.NewSpaceEntry(id)
	*space.Data = *original.Space.Data
	if err := db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Insert(c, space.Record) }); err != nil {
		t.Fatal(err)
	}
	if got, err := ResolvePersonalSpace(ctx, nil); err == nil || got != "" {
		t.Fatalf("orphan accepted: %q %v", got, err)
	}
}

func TestResolvePersonalSpaceConcurrentMissingCreators(t *testing.T) {
	fixtureCtx, db, bootstrap := personalResolverFixture(t)
	deadlineCtx, cancel := context.WithTimeout(fixtureCtx, 10*time.Second)
	defer cancel()
	ctx := facade.NewContextWithUserID(deadlineCtx, fixtureCtx.User().GetUserID())
	baseAuth := sneatauth.GetUserInfo
	var authMu sync.Mutex
	authCalls := 0
	ready := make(chan struct{})
	sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
		authMu.Lock()
		authCalls++
		if authCalls == 2 {
			close(ready)
		}
		authMu.Unlock()
		select {
		case <-ready:
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for both auth lookups: %w", ctx.Err())
		}
		return baseAuth(ctx, uid)
	}
	baseWorker := dal4userus.RunUserWorker
	t.Cleanup(func() { dal4userus.RunUserWorker = baseWorker })
	var creationAttempts atomic.Int32
	var missingReads atomic.Int32
	bothReadMissing := make(chan struct{})
	dal4userus.RunUserWorker = func(c facade.ContextWithUser, required bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return baseWorker(c, required, func(c facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
			select {
			case <-ready:
				creationAttempts.Add(1)
				if !p.User.Record.Exists() {
					switch missingReads.Add(1) {
					case 1:
						select {
						case <-bothReadMissing:
						case <-c.Done():
							return fmt.Errorf("waiting for both missing-user transaction reads: %w", c.Err())
						}
					case 2:
						close(bothReadMissing)
					}
				}
			default:
			}
			return worker(c, tx, p)
		})
	}
	var wg sync.WaitGroup
	ids := make([]coretypes.SpaceID, 2)
	errs := make([]error, 2)
	for i := range ids {
		wg.Add(1)
		go func(i int) { defer wg.Done(); ids[i], errs[i] = ResolvePersonalSpace(ctx, bootstrap) }(i)
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] == "" || ids[i] != ids[0] {
			t.Fatalf("creator %d: id=%q err=%v all=%v", i, ids[i], errs[i], ids)
		}
	}
	if missingReads.Load() != 2 || creationAttempts.Load() < 3 {
		t.Fatalf("forced missing-user conflict did not retry: missingReads=%d attempts=%d", missingReads.Load(), creationAttempts.Load())
	}
	user, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID())
	if err != nil || len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)) != 1 {
		t.Fatalf("competing creation: user=%+v err=%v", user.Data, err)
	}
}

func TestResolvePersonalSpaceConcurrentFamilyOnly(t *testing.T) {
	ctx, db, bootstrap := personalResolverFixture(t)
	if _, err := CreateUserRecords(ctx, dto4auth.DataToCreateUser{AuthAccount: bootstrap.AuthAccount, Email: "resolver@example.test", RemoteClient: bootstrap.RemoteClient}, false); err != nil {
		t.Fatal(err)
	}
	family, err := facade4spaceus.CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeFamily})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	ids := make([]coretypes.SpaceID, 2)
	errs := make([]error, 2)
	for i := range ids {
		wg.Add(1)
		go func(i int) { defer wg.Done(); <-start; ids[i], errs[i] = ResolvePersonalSpace(ctx, nil) }(i)
	}
	close(start)
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] == "" || ids[i] != ids[0] {
			t.Fatalf("concurrent family-only caller %d: id=%q err=%v all=%v", i, ids[i], errs[i], ids)
		}
	}
	user, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID())
	if err != nil || len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeFamily)) != 1 || len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)) != 1 || user.Data.GetFamilySpaceID() != family.Space.ID {
		t.Fatalf("family-only concurrent result: user=%+v err=%v", user.Data, err)
	}
}

func TestResolvePersonalSpaceConcurrentSignupWinner(t *testing.T) {
	for _, tombstone := range []bool{false, true} {
		name := "current_winner"
		if tombstone {
			name = "tombstone_winner"
		}
		t.Run(name, func(t *testing.T) {
			ctx, db, bootstrap := personalResolverFixture(t)
			baseAuth := sneatauth.GetUserInfo
			started := make(chan struct{})
			release := make(chan struct{})
			sneatauth.GetUserInfo = func(c context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
				close(started)
				<-release
				return baseAuth(c, uid)
			}
			result := make(chan struct {
				id  coretypes.SpaceID
				err error
			}, 1)
			go func() {
				id, err := ResolvePersonalSpace(ctx, bootstrap)
				result <- struct {
					id  coretypes.SpaceID
					err error
				}{id, err}
			}()
			<-started
			info, err := baseAuth(ctx, ctx.User().GetUserID())
			if err != nil {
				t.Fatal(err)
			}
			winnerDTO := dto4auth.DataToCreateUser{AuthAccount: bootstrap.AuthAccount, Email: "winner@example.test", EmailIsVerified: true, Names: person.NameFields{FullName: "Winner Profile"}, RemoteClient: bootstrap.RemoteClient}
			err = dal4userus.RunUserWorker(ctx, false, func(c facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
				params := CreateUserWorkerParams{UserWorkerParams: p}
				if err := CreateUserRecordsTxWorker(c, tx, info, winnerDTO, &params, true); err != nil {
					return err
				}
				return dal.ApplyChanges(c, tx, &params.Changes)
			})
			if err != nil {
				t.Fatal(err)
			}
			if tombstone {
				mutatePersonalFixture(t, ctx, db, "", func(u *dbo4userus.UserDbo) { u.MergedIntoUserID = "other" }, nil)
			}
			before, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID())
			if err != nil {
				t.Fatal(err)
			}
			beforeJSON, err := json.Marshal(before.Data)
			if err != nil {
				t.Fatal(err)
			}
			close(release)
			got := <-result
			if tombstone {
				if got.err == nil || got.id != "" {
					t.Fatalf("tombstone accepted: %+v", got)
				}
			} else if got.err != nil || got.id == "" {
				t.Fatalf("winner not reused: %+v", got)
			}
			after, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID())
			if err != nil {
				t.Fatal(err)
			}
			afterJSON, err := json.Marshal(after.Data)
			if err != nil {
				t.Fatal(err)
			}
			if string(beforeJSON) != string(afterJSON) {
				t.Fatalf("concurrent winner profile mutated\nbefore=%s\nafter=%s", beforeJSON, afterJSON)
			}
		})
	}
}

func personalResolverFixture(t *testing.T) (facade.ContextWithUser, dal.DB, *VerifiedPersonalBootstrap) {
	t.Helper()
	ctx, db := sneatcoretesting.ContextWithMemoryDB(context.Background())
	const userID = "resolver-user"
	ctxWithUser := facade.NewContextWithUserID(ctx, userID)
	previousAuth := sneatauth.GetUserInfo
	t.Cleanup(func() { sneatauth.GetUserInfo = previousAuth })
	sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{
			AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: userID, ProviderID: "firebase", Email: "resolver@example.test"},
			ProviderUserInfo:     []*sneatauth.AuthProviderUserInfo{{UID: "google-user", ProviderID: "google.com", Email: "resolver@example.test"}},
			EmailVerified:        true,
		}, nil
	}
	facade4spaceus.RegisterContactusSpaceContributor(fakeContactusSpaceContributor{})
	bootstrap := &VerifiedPersonalBootstrap{
		AuthAccount:  appuser.AccountKey{Provider: "google.com", ID: "google-user"},
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	return ctxWithUser, db, bootstrap
}

func TestResolvePersonalSpaceInitializesMissingUserAndReuses(t *testing.T) {
	ctxWithUser, db, bootstrap := personalResolverFixture(t)
	spaceID, err := ResolvePersonalSpace(ctxWithUser, bootstrap)
	if err != nil || spaceID == coretypes.SpaceID("") {
		t.Fatalf("first resolve: space=%q err=%v", spaceID, err)
	}
	again, err := ResolvePersonalSpace(ctxWithUser, nil)
	if err != nil || again != spaceID {
		t.Fatalf("repeat resolve: space=%q err=%v, want %q", again, err, spaceID)
	}
	user, err := dal4userus.GetUserByID(ctxWithUser, db, ctxWithUser.User().GetUserID())
	if err != nil || len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)) != 1 || len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeFamily)) != 1 {
		t.Fatalf("default spaces: user=%+v err=%v", user.Data, err)
	}
}

func TestCreateUserRecordsPasswordWithoutDisplayName(t *testing.T) {
	ctx, db, _ := personalResolverFixture(t)
	sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
			UID: ctx.User().GetUserID(), ProviderID: "firebase", Email: "password@example.test",
		}}, nil
	}
	_, err := CreateUserRecords(ctx, dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "password", ID: "password@example.test"},
		Email:       "password@example.test", RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	user, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID())
	if err != nil || len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)) != 1 {
		t.Fatalf("password signup without names: user=%+v err=%v", user.Data, err)
	}
}

func TestResolvePersonalSpaceFillsFamilyOnlyUser(t *testing.T) {
	ctx, db, bootstrap := personalResolverFixture(t)
	_, err := CreateUserRecords(ctx, dto4auth.DataToCreateUser{
		AuthAccount: bootstrap.AuthAccount, Email: "resolver@example.test", EmailIsVerified: true,
		RemoteClient: bootstrap.RemoteClient,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	family, err := facade4spaceus.CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeFamily})
	if err != nil {
		t.Fatal(err)
	}
	personal, err := ResolvePersonalSpace(ctx, nil)
	if err != nil || personal == "" || personal == family.Space.ID {
		t.Fatalf("family-only resolve: personal=%q family=%q err=%v", personal, family.Space.ID, err)
	}
	user := dbo4userus.NewUserEntry(ctx.User().GetUserID())
	if err := db.Get(ctx, user.Record); err != nil {
		t.Fatal(err)
	}
	if len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)) != 1 || len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeFamily)) != 1 ||
		!strings.HasPrefix(string(personal), "sp") {
		t.Fatalf("unexpected spaces: %+v", user.Data.Spaces)
	}
}

func TestResolvePersonalSpaceRejectsUnprovedBootstrap(t *testing.T) {
	ctx, db, bootstrap := personalResolverFixture(t)
	_ = db
	if _, err := ResolvePersonalSpace(nil, bootstrap); err == nil {
		t.Fatal("nil user context accepted")
	}
	if _, err := ResolvePersonalSpace(ctx, nil); err == nil {
		t.Fatal("missing bootstrap accepted for missing user")
	}
	baseline := sneatauth.GetUserInfo
	for _, tc := range []struct {
		name   string
		modify func(*VerifiedPersonalBootstrap)
		info   *sneatauth.AuthUserInfo
		err    error
	}{
		{name: "app_scope", modify: func(b *VerifiedPersonalBootstrap) { b.AuthAccount.App = "other" }},
		{name: "unknown_provider", modify: func(b *VerifiedPersonalBootstrap) { b.AuthAccount.Provider = "firebase" }},
		{name: "no_account_id", modify: func(b *VerifiedPersonalBootstrap) { b.AuthAccount.ID = "" }},
		{name: "invalid_remote_client", modify: func(b *VerifiedPersonalBootstrap) { b.RemoteClient = dbmodels.RemoteClientInfo{} }},
		{name: "auth_error", err: errors.New("auth unavailable")},
		{name: "nil_auth_info", info: &sneatauth.AuthUserInfo{}},
		{name: "wrong_uid", info: &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: "other", ProviderID: "google.com"}}},
		{name: "disabled", info: &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: ctx.User().GetUserID(), ProviderID: "google.com"}, Disabled: true}},
		{name: "nil_provider_entry", info: &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: ctx.User().GetUserID(), ProviderID: "firebase"}, ProviderUserInfo: []*sneatauth.AuthProviderUserInfo{nil}}},
		{name: "ambiguous_provider_entries", info: &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: ctx.User().GetUserID(), ProviderID: "firebase"}, ProviderUserInfo: []*sneatauth.AuthProviderUserInfo{{UID: "google-user", ProviderID: "google.com"}, {UID: "google-user", ProviderID: "google.com"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := *bootstrap
			if tc.modify != nil {
				tc.modify(&candidate)
			}
			sneatauth.GetUserInfo = baseline
			if tc.err != nil || tc.info != nil {
				sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) { return tc.info, tc.err }
			}
			if _, err := ResolvePersonalSpace(ctx, &candidate); err == nil {
				t.Fatal("unproved bootstrap accepted")
			}
		})
	}
	sneatauth.GetUserInfo = baseline
	if _, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID()); err == nil {
		t.Fatal("unproved bootstrap wrote user")
	}
}
