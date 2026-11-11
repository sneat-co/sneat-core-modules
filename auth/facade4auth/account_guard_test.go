// Copyright 2026 Sneat.co

package facade4auth

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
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

var initTestPolicyOnce sync.Once

func ensureTestPolicy(t *testing.T) {
	t.Helper()
	var installErr error
	initTestPolicyOnce.Do(func() {
		p, err := sneatauth.NewReservedExternalUIDPolicy([]string{
			"reserved-actor-uid",
			"reserved-target-uid",
			"reserved-resolved-uid",
			"reserved-bootstrap-uid",
		})
		if err != nil {
			installErr = err
			return
		}
		installErr = accountguard.InstallPolicy(p)
	})
	if installErr != nil {
		t.Fatalf("failed to install test policy: %v", installErr)
	}
}

type dummyUserCtx struct {
	id string
}

func (u dummyUserCtx) GetUserID() string { return u.id }

func TestCreateUserRecords_AccountGuardAndMalformedChecks(t *testing.T) {
	ensureTestPolicy(t)
	ctx := context.Background()

	origGetUserInfo := sneatauth.GetUserInfo
	defer func() { sneatauth.GetUserInfo = origGetUserInfo }()

	db := sneatcoretesting.NewMemoryDB()
	cDB := &countedAuthDB{DB: db}
	baseCtx := facade.WithSneatDB(ctx, cDB)

	validClientData := dto4auth.DataToCreateUser{
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"},
	}

	t.Run("public_alias_CreateUserRecords_reserved_actor_uid_zero_sdk_reads", func(t *testing.T) {
		cDB.txCount = 0
		cDB.reads = 0
		cDB.writes = 0
		getUserInfoCalls := 0
		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			getUserInfoCalls++
			return &sneatauth.AuthUserInfo{
				AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: uid},
			}, nil
		}

		userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: "reserved-actor-uid"})
		_, err := CreateUserRecords(userCtx, validClientData, false)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
		if getUserInfoCalls != 0 {
			t.Fatalf("expected 0 GetUserInfo calls on reserved actor UID, got %d", getUserInfoCalls)
		}
		if cDB.txCount != 0 {
			t.Fatalf("expected 0 DB transactions before SDK/DB on reserved actor UID, got %d", cDB.txCount)
		}
		if cDB.writes != 0 {
			t.Fatalf("expected 0 DB writes on reserved actor UID, got %d", cDB.writes)
		}
	})

	t.Run("public_alias_CreateUserRecords_nil_context_or_missing_user_returns_unauthorized", func(t *testing.T) {
		cDB.txCount = 0
		cDB.reads = 0
		cDB.writes = 0

		_, err := CreateUserRecords(nil, validClientData, false)
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for nil context, got: %v", err)
		}

		ctxWithoutUser := facade.NewContextWithUser(baseCtx, nil)
		_, err = CreateUserRecords(ctxWithoutUser, validClientData, false)
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for context with nil user, got: %v", err)
		}

		_, err = CreateUserRecordsFromClient(nil, validClientData, false, "")
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for nil context in CreateUserRecordsFromClient, got: %v", err)
		}

		if cDB.txCount != 0 || cDB.writes != 0 {
			t.Fatalf("expected 0 DB transactions and 0 writes on missing user context")
		}
	})

	t.Run("public_alias_CreateUserRecordsFromClient_malformed_nested_auth_info_no_panic", func(t *testing.T) {
		cDB.txCount = 0
		cDB.reads = 0
		cDB.writes = 0
		getUserInfoCalls := 0
		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			getUserInfoCalls++
			// M1: AuthProviderUserInfo is nil (malformed embedded pointer)
			return &sneatauth.AuthUserInfo{
				AuthProviderUserInfo: nil,
			}, nil
		}

		userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: "ordinary-actor-uid"})
		_, err := CreateUserRecordsFromClient(userCtx, validClientData, false, "")
		if !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			t.Fatalf("expected ErrInvalidExternalUID for malformed nested AuthUserInfo, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
		if getUserInfoCalls != 1 {
			t.Fatalf("expected 1 GetUserInfo call, got %d", getUserInfoCalls)
		}
		if cDB.txCount != 0 {
			t.Fatalf("expected 0 DB transactions after malformed nested result, got %d", cDB.txCount)
		}
		if cDB.writes != 0 {
			t.Fatalf("expected 0 DB writes after malformed nested result, got %d", cDB.writes)
		}
	})

	t.Run("public_alias_CreateUserRecords_top_level_nil_auth_info_rejected", func(t *testing.T) {
		cDB.txCount = 0
		cDB.reads = 0
		cDB.writes = 0
		getUserInfoCalls := 0
		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			getUserInfoCalls++
			return nil, nil
		}

		userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: "ordinary-actor-uid"})
		_, err := CreateUserRecords(userCtx, validClientData, false)
		if !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			t.Fatalf("expected ErrInvalidExternalUID for nil AuthUserInfo, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
		if getUserInfoCalls != 1 {
			t.Fatalf("expected 1 GetUserInfo call, got %d", getUserInfoCalls)
		}
		if cDB.txCount != 0 {
			t.Fatalf("expected 0 DB transactions after nil AuthUserInfo, got %d", cDB.txCount)
		}
		if cDB.writes != 0 {
			t.Fatalf("expected 0 DB writes after nil AuthUserInfo, got %d", cDB.writes)
		}
	})

	t.Run("public_alias_CreateUserRecords_blank_resolved_uid_rejected", func(t *testing.T) {
		cDB.txCount = 0
		cDB.reads = 0
		cDB.writes = 0
		getUserInfoCalls := 0
		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			getUserInfoCalls++
			return &sneatauth.AuthUserInfo{
				AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
					UID: "   ",
				},
			}, nil
		}

		userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: "ordinary-actor-uid"})
		_, err := CreateUserRecords(userCtx, validClientData, false)
		if !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			t.Fatalf("expected ErrInvalidExternalUID for blank resolved UID, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
		if getUserInfoCalls != 1 {
			t.Fatalf("expected 1 GetUserInfo call, got %d", getUserInfoCalls)
		}
		if cDB.txCount != 0 {
			t.Fatalf("expected 0 DB transactions after blank resolved UID, got %d", cDB.txCount)
		}
		if cDB.writes != 0 {
			t.Fatalf("expected 0 DB writes after blank resolved UID, got %d", cDB.writes)
		}
	})

	t.Run("public_alias_CreateUserRecordsForApp_resolved_uid_reserved_rejected", func(t *testing.T) {
		cDB.txCount = 0
		cDB.reads = 0
		cDB.writes = 0
		getUserInfoCalls := 0
		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			getUserInfoCalls++
			return &sneatauth.AuthUserInfo{
				AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
					UID: "reserved-resolved-uid",
				},
			}, nil
		}

		userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: "ordinary-actor-uid"})
		_, err := CreateUserRecordsForApp(userCtx, validClientData, false, "datatug")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for resolved UID, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
		if getUserInfoCalls != 1 {
			t.Fatalf("expected 1 GetUserInfo call, got %d", getUserInfoCalls)
		}
		if cDB.txCount != 0 {
			t.Fatalf("expected 0 DB transactions after reserved resolved UID, got %d", cDB.txCount)
		}
		if cDB.writes != 0 {
			t.Fatalf("expected 0 DB writes after reserved resolved UID, got %d", cDB.writes)
		}
	})

	t.Run("public_alias_CreateUserRecords_provider_error_precedence_retained", func(t *testing.T) {
		cDB.txCount = 0
		cDB.reads = 0
		cDB.writes = 0
		getUserInfoCalls := 0
		expectedProviderErr := errors.New("upstream auth provider network timeout")
		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			getUserInfoCalls++
			return nil, expectedProviderErr
		}

		userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: "ordinary-actor-uid"})
		_, err := CreateUserRecords(userCtx, validClientData, false)
		if !errors.Is(err, expectedProviderErr) {
			t.Fatalf("expected provider error to be preserved, got: %v", err)
		}
		if errors.Is(err, sneatauth.ErrReservedExternalUID) || errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			t.Fatalf("provider error must NOT be relabeled as account guard error: %v", err)
		}
		if getUserInfoCalls != 1 {
			t.Fatalf("expected 1 GetUserInfo call, got %d", getUserInfoCalls)
		}
		if cDB.txCount != 0 {
			t.Fatalf("expected 0 DB transactions on provider error, got %d", cDB.txCount)
		}
		if cDB.writes != 0 {
			t.Fatalf("expected 0 DB writes, got %d", cDB.writes)
		}
	})
}

func TestCreateUserRecordsTxWorker_DirectGuards(t *testing.T) {
	ensureTestPolicy(t)
	ctx := context.Background()
	userToCreate := dto4auth.DataToCreateUser{}

	t.Run("malformed_embedded_pointer_rejected_without_panic", func(t *testing.T) {
		userEntry := dbo4userus.NewUserEntry("ordinary-target-uid")
		params := CreateUserWorkerParams{
			UserWorkerParams: &dal4userus.UserWorkerParams{
				User: userEntry,
			},
		}
		// M1: AuthProviderUserInfo is nil
		userInfo := &sneatauth.AuthUserInfo{
			AuthProviderUserInfo: nil,
		}

		// Direct exported worker variant 1
		err := CreateUserRecordsTxWorker(ctx, nil, userInfo, userToCreate, &params, false)
		if !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			t.Fatalf("expected ErrInvalidExternalUID on nil AuthProviderUserInfo, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}

		// Direct exported worker variant 2
		err = CreateUserRecordsTxWorkerForApp(ctx, nil, userInfo, userToCreate, &params, false, "")
		if !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			t.Fatalf("expected ErrInvalidExternalUID on nil AuthProviderUserInfo, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
	})

	t.Run("reserved_target_uid_rejected", func(t *testing.T) {
		userEntry := dbo4userus.NewUserEntry("reserved-target-uid")
		params := CreateUserWorkerParams{
			UserWorkerParams: &dal4userus.UserWorkerParams{
				User: userEntry,
			},
		}
		userInfo := &sneatauth.AuthUserInfo{
			AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
				UID: "ordinary-auth-user",
			},
		}
		err := CreateUserRecordsTxWorkerForApp(ctx, nil, userInfo, userToCreate, &params, false, "")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
	})

	t.Run("reserved_resolved_uid_rejected", func(t *testing.T) {
		userEntry := dbo4userus.NewUserEntry("ordinary-target-uid")
		params := CreateUserWorkerParams{
			UserWorkerParams: &dal4userus.UserWorkerParams{
				User: userEntry,
			},
		}
		userInfo := &sneatauth.AuthUserInfo{
			AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
				UID: "reserved-resolved-uid",
			},
		}
		err := CreateUserRecordsTxWorker(ctx, nil, userInfo, userToCreate, &params, false)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
	})
}

type countedAuthDB struct {
	dal.DB
	txCount int
	reads   int
	writes  int
}

func (c *countedAuthDB) RunReadwriteTransaction(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	c.txCount++
	return c.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		ctxTx := &countedAuthTx{ReadwriteTransaction: tx, db: c}
		return f(ctx, ctxTx)
	}, options...)
}

func (c *countedAuthDB) RunReadonlyTransaction(ctx context.Context, f func(ctx context.Context, tx dal.ReadTransaction) error, options ...dal.TransactionOption) error {
	c.txCount++
	return c.DB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		ctxTx := &countedAuthReadTx{ReadTransaction: tx, db: c}
		return f(ctx, ctxTx)
	}, options...)
}

type countedAuthTx struct {
	dal.ReadwriteTransaction
	db *countedAuthDB
}

func (t *countedAuthTx) Get(ctx context.Context, record dalrecord.Record) error {
	t.db.reads++
	return t.ReadwriteTransaction.Get(ctx, record)
}

func (t *countedAuthTx) Set(ctx context.Context, record dalrecord.Record) error {
	t.db.writes++
	return t.ReadwriteTransaction.Set(ctx, record)
}

func (t *countedAuthTx) Insert(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error {
	t.db.writes++
	return t.ReadwriteTransaction.Insert(ctx, record, opts...)
}

type countedAuthReadTx struct {
	dal.ReadTransaction
	db *countedAuthDB
}

func (t *countedAuthReadTx) Get(ctx context.Context, record dalrecord.Record) error {
	t.db.reads++
	return t.ReadTransaction.Get(ctx, record)
}

func TestResolvePersonalSpace_AccountGuardAndVariants(t *testing.T) {
	ensureTestPolicy(t)
	ctx := context.Background()

	origGetUserInfo := sneatauth.GetUserInfo
	defer func() { sneatauth.GetUserInfo = origGetUserInfo }()

	t.Run("real_public_ResolvePersonalSpace_existing_owned_space_variant", func(t *testing.T) {
		ctxWithUser, db, bootstrap := personalResolverFixture(t)
		cDB := &countedAuthDB{DB: db}
		ctxWithCountedDB := facade.NewContextWithUser(facade.WithSneatDB(ctxWithUser, cDB), ctxWithUser.User())

		// First call: missing user + bootstrap initializes user and space
		spaceID, err := ResolvePersonalSpace(ctxWithCountedDB, bootstrap)
		if err != nil || spaceID == "" {
			t.Fatalf("first resolve failed: space=%q err=%v", spaceID, err)
		}

		// Reset counters before testing existing owned space variant
		cDB.txCount = 0
		cDB.reads = 0
		cDB.writes = 0

		// Second call: REAL public ResolvePersonalSpace on existing owned space with nil bootstrap
		againSpaceID, err := ResolvePersonalSpace(ctxWithCountedDB, nil)
		if err != nil {
			t.Fatalf("repeat resolve failed: %v", err)
		}
		if againSpaceID != spaceID {
			t.Fatalf("expected existing space %q, got %q", spaceID, againSpaceID)
		}

		// Counted DB proof: reads user and space, 0 writes (no mutations to existing space)
		if cDB.reads == 0 {
			t.Fatalf("expected reads when loading existing user and verifying owner")
		}
		if cDB.writes != 0 {
			t.Fatalf("expected 0 writes when resolving existing owned space, got %d", cDB.writes)
		}

		// Postcommit check proof: verify the persisted user record points to the space
		user, err := dal4userus.GetUserByID(ctxWithUser, db, ctxWithUser.User().GetUserID())
		if err != nil {
			t.Fatalf("failed to reload user: %v", err)
		}
		personal := user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)
		if len(personal) != 1 || personal[string(spaceID)] == nil {
			t.Fatalf("expected personal space brief pointing to %s, got: %+v", spaceID, personal)
		}
	})

	t.Run("real_public_ResolvePersonalSpace_missing_and_bootstrap_variant", func(t *testing.T) {
		ctxWithUser, db, bootstrap := personalResolverFixture(t)
		cDB := &countedAuthDB{DB: db}
		ctxWithCountedDB := facade.NewContextWithUser(facade.WithSneatDB(ctxWithUser, cDB), ctxWithUser.User())

		sdkCalls := 0
		origAuth := sneatauth.GetUserInfo
		defer func() { sneatauth.GetUserInfo = origAuth }()
		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			sdkCalls++
			return origAuth(ctx, uid)
		}

		spaceID, err := ResolvePersonalSpace(ctxWithCountedDB, bootstrap)
		if err != nil {
			t.Fatalf("expected ResolvePersonalSpace with bootstrap to succeed, got: %v", err)
		}
		if spaceID == "" {
			t.Fatalf("expected non-empty spaceID")
		}
		if sdkCalls != 1 {
			t.Fatalf("expected exactly 1 GetUserInfo SDK call, got %d", sdkCalls)
		}
		if cDB.writes == 0 {
			t.Fatalf("expected DB writes for missing user + space creation")
		}

		// Owner check verified
		user, err := dal4userus.GetUserByID(ctxWithUser, db, ctxWithUser.User().GetUserID())
		if err != nil {
			t.Fatalf("failed to reload user: %v", err)
		}
		if user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)[string(spaceID)] == nil {
			t.Fatalf("expected personal space brief in created user")
		}
	})

	t.Run("real_public_ResolvePersonalSpace_malformed_auth_info_rejected_without_panic", func(t *testing.T) {
		ctxWithUser, db, bootstrap := personalResolverFixture(t)
		cDB := &countedAuthDB{DB: db}
		ctxWithCountedDB := facade.NewContextWithUser(facade.WithSneatDB(ctxWithUser, cDB), ctxWithUser.User())

		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			// M1 malformed: AuthProviderUserInfo is nil
			return &sneatauth.AuthUserInfo{
				AuthProviderUserInfo: nil,
			}, nil
		}

		_, err := ResolvePersonalSpace(ctxWithCountedDB, bootstrap)
		if err == nil {
			t.Fatalf("expected error on nil AuthProviderUserInfo")
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
		if cDB.writes != 0 {
			t.Fatalf("expected 0 DB writes on malformed auth info, got %d", cDB.writes)
		}
	})

	t.Run("real_public_ResolvePersonalSpace_reserved_actor_uid_zero_sdk_and_zero_db", func(t *testing.T) {
		sdkCalls := 0
		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			sdkCalls++
			return &sneatauth.AuthUserInfo{
				AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: uid},
			}, nil
		}

		db := sneatcoretesting.NewMemoryDB()
		cDB := &countedAuthDB{DB: db}
		baseCtx := facade.WithSneatDB(ctx, cDB)
		userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: "reserved-actor-uid"})

		_, err := ResolvePersonalSpace(userCtx, nil)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
		if sdkCalls != 0 {
			t.Fatalf("expected 0 SDK calls on reserved actor UID, got %d", sdkCalls)
		}
		if cDB.txCount != 0 {
			t.Fatalf("expected 0 DB transactions on reserved actor UID, got %d", cDB.txCount)
		}
	})

	t.Run("real_public_ResolvePersonalSpace_mismatched_principal_refusal", func(t *testing.T) {
		ctxWithUser, db, bootstrap := personalResolverFixture(t)
		cDB := &countedAuthDB{DB: db}
		ctxWithCountedDB := facade.NewContextWithUser(facade.WithSneatDB(ctxWithUser, cDB), ctxWithUser.User())

		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			return &sneatauth.AuthUserInfo{
				AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
					UID:        "reserved-bootstrap-uid",
					ProviderID: "google.com",
				},
			}, nil
		}

		_, err := ResolvePersonalSpace(ctxWithCountedDB, bootstrap)
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized, got: %v", err)
		}
		if cDB.writes != 0 {
			t.Fatalf("expected 0 writes, got %d", cDB.writes)
		}
	})

	t.Run("real_public_ResolvePersonalSpace_existing_user_with_reserved_id_rejected", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		cDB := &countedAuthDB{DB: db}
		baseCtx := facade.WithSneatDB(ctx, cDB)

		// Seed valid user under reserved-target-uid
		const reservedUID = "reserved-target-uid"
		userEntry := dbo4userus.NewUserEntry(reservedUID)
		userEntry.Data.ContactBase = briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   "unknown",
				Names:    &person.NameFields{FirstName: "Reserved", LastName: "User"},
				AgeGroup: "unknown",
			},
			Status: "active",
		}
		userEntry.Data.Created = dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		}
		if insertErr := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, userEntry.Record)
		}); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		// Reset counters before testing ResolvePersonalSpace
		cDB.txCount = 0
		cDB.reads = 0
		cDB.writes = 0

		userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: reservedUID})
		_, err := ResolvePersonalSpace(userCtx, nil)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized, got: %v", err)
		}

		// Assert no facade database/SDK effects after seeding
		if cDB.txCount != 0 {
			t.Fatalf("expected 0 DB transactions for reserved actor UID, got %d", cDB.txCount)
		}
		if cDB.writes != 0 {
			t.Fatalf("expected 0 DB writes, got %d", cDB.writes)
		}
	})

	t.Run("missing_user_without_bootstrap_returns_unauthorized", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		baseCtx := facade.WithSneatDB(ctx, db)
		userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: "ordinary-actor-uid"})

		_, err := ResolvePersonalSpace(userCtx, nil)
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized (personalAccountUnavailable), got: %v", err)
		}
	})

	t.Run("preparePersonalBootstrap_malformed_auth_info_rejected_without_panic", func(t *testing.T) {
		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			return &sneatauth.AuthUserInfo{
				AuthProviderUserInfo: nil,
			}, nil
		}

		bootstrap := &VerifiedPersonalBootstrap{
			AuthAccount: appuser.AccountKey{Provider: "google.com", ID: "test@example.com"},
		}
		_, _, err := preparePersonalBootstrap(ctx, "ordinary-actor-uid", bootstrap)
		if err == nil {
			t.Fatalf("expected error on nil AuthProviderUserInfo")
		}
	})

	t.Run("preparePersonalBootstrap_mismatched_principal_refusal", func(t *testing.T) {
		sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
			return &sneatauth.AuthUserInfo{
				AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
					UID:        "reserved-bootstrap-uid",
					ProviderID: "google.com",
				},
			}, nil
		}

		bootstrap := &VerifiedPersonalBootstrap{
			AuthAccount: appuser.AccountKey{Provider: "google.com", ID: "test@example.com"},
		}
		_, _, err := preparePersonalBootstrap(ctx, "ordinary-actor-uid", bootstrap)
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized classification, got: %v", err)
		}
	})
}

func TestCreateUserRecords_UnconfiguredProcess(t *testing.T) {
	if os.Getenv("TEST_UNCONFIGURED_AUTH_PROCESS") == "1" {
		if p := accountguard.CurrentPolicy(); p != nil {
			t.Fatalf("expected newly created holder to be unconfigured (nil policy), got %v", p)
		}
		ctx := context.Background()
		db := sneatcoretesting.NewMemoryDB()
		baseCtx := facade.WithSneatDB(ctx, db)

		origGetUserInfo := sneatauth.GetUserInfo
		defer func() { sneatauth.GetUserInfo = origGetUserInfo }()

		t.Run("unconfigured_ordinary_user_with_optional_fields_succeeds", func(t *testing.T) {
			const ordinaryUID = "ordinary-full-user"
			sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
				return &sneatauth.AuthUserInfo{
					AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
						UID:         uid,
						ProviderID:  "google.com",
						Email:       "ordinary@example.com",
						DisplayName: "Ordinary User",
					},
					EmailVerified: true,
				}, nil
			}

			userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: ordinaryUID})
			data := dto4auth.DataToCreateUser{
				AuthAccount:     appuser.AccountKey{Provider: "google.com", ID: "ordinary@example.com"},
				Email:           "ordinary@example.com",
				EmailIsVerified: true,
				Names:           person.NameFields{FullName: "Ordinary User"},
				RemoteClient:    dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"},
			}

			params, err := CreateUserRecords(userCtx, data, false)
			if err != nil {
				t.Fatalf("expected success on unconfigured policy, got: %v", err)
			}
			if params.User.ID != ordinaryUID {
				t.Fatalf("expected created user ID %q, got %q", ordinaryUID, params.User.ID)
			}
		})

		t.Run("unconfigured_ordinary_user_with_empty_optional_fields_succeeds", func(t *testing.T) {
			const ordinaryNoMetaUID = "ordinary-no-meta-user"
			sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
				return &sneatauth.AuthUserInfo{
					AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
						UID:        uid,
						ProviderID: "password",
						Email:      "nometa@example.com",
					},
				}, nil
			}

			userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: ordinaryNoMetaUID})
			data := dto4auth.DataToCreateUser{
				RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"},
			}

			params, err := CreateUserRecords(userCtx, data, false)
			if err != nil {
				t.Fatalf("expected success with omitted optional metadata, got: %v", err)
			}
			if params.User.ID != ordinaryNoMetaUID {
				t.Fatalf("expected user ID %q, got %q", ordinaryNoMetaUID, params.User.ID)
			}
		})

		t.Run("unconfigured_anonymous_user_succeeds", func(t *testing.T) {
			const anonUID = "anonymous-user-uid"
			sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
				// Firebase anonymous auth shape: UID present, no email, no display name, no provider info
				return &sneatauth.AuthUserInfo{
					AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
						UID:        uid,
						ProviderID: "firebase",
					},
				}, nil
			}

			userCtx := facade.NewContextWithUser(baseCtx, dummyUserCtx{id: anonUID})
			data := dto4auth.DataToCreateUser{
				RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"},
			}

			params, err := CreateUserRecords(userCtx, data, false)
			if err != nil {
				t.Fatalf("expected anonymous user creation to succeed on unconfigured policy, got: %v", err)
			}
			if params.User.ID != anonUID {
				t.Fatalf("expected user ID %q, got %q", anonUID, params.User.ID)
			}
			if params.User.Data.Title != "Unnamed user" {
				t.Fatalf("expected default title 'Unnamed user', got %q", params.User.Data.Title)
			}
		})
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestCreateUserRecords_UnconfiguredProcess$")
	cmd.Env = append(os.Environ(), "TEST_UNCONFIGURED_AUTH_PROCESS=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess failed: %v\nOutput: %s", err, string(out))
	}
}
