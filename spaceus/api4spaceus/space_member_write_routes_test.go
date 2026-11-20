package api4spaceus

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/facade4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// Issues sneat-co/sneat-core-modules#410 and #412: the Space-level write
// routes admitted ANY signed-in user to a `system` Space, because
// authorizeSpaceAccess and GetRecords skip the membership check there by
// design (per-record authorization belongs to the owning extension). These
// routes write the Space itself, or records of a collection no extension
// guards, so they must require real membership whatever the Space type.

const (
	writeRouteSpaceID  = coretypes.SpaceID("s_write_route")
	writeRouteMember   = "member_user"
	writeRouteOutsider = "outsider_user"
	writeRouteModule   = coretypes.ExtID("write_route_mod")
	writeRouteColl     = "items"
)

// writeCountingDB counts every write made inside a read-write transaction.
// The routes under test write only transactionally.
type writeCountingDB struct {
	dal.DB
	writes int
}

func (c *writeCountingDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return c.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, &writeCountingTx{ReadwriteTransaction: tx, db: c})
	}, options...)
}

type writeCountingTx struct {
	dal.ReadwriteTransaction
	db *writeCountingDB
}

func (t *writeCountingTx) Set(ctx context.Context, r dalrecord.Record) error {
	t.db.writes++
	return t.ReadwriteTransaction.Set(ctx, r)
}

func (t *writeCountingTx) SetMulti(ctx context.Context, records []dalrecord.Record) error {
	t.db.writes += len(records)
	return t.ReadwriteTransaction.SetMulti(ctx, records)
}

func (t *writeCountingTx) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	t.db.writes++
	return t.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (t *writeCountingTx) InsertMulti(ctx context.Context, records []dalrecord.Record, opts ...dal.InsertOption) error {
	t.db.writes += len(records)
	return t.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

func (t *writeCountingTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	t.db.writes++
	return t.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (t *writeCountingTx) UpdateRecord(ctx context.Context, r dalrecord.Record, updates []update.Update, preconditions ...dal.Precondition) error {
	t.db.writes++
	return t.ReadwriteTransaction.UpdateRecord(ctx, r, updates, preconditions...)
}

func (t *writeCountingTx) UpdateMulti(ctx context.Context, keys []*dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	t.db.writes += len(keys)
	return t.ReadwriteTransaction.UpdateMulti(ctx, keys, updates, preconditions...)
}

func (t *writeCountingTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	t.db.writes++
	return t.ReadwriteTransaction.Delete(ctx, key)
}

func (t *writeCountingTx) DeleteMulti(ctx context.Context, keys []*dalrecord.Key) error {
	t.db.writes += len(keys)
	return t.ReadwriteTransaction.DeleteMulti(ctx, keys)
}

// writeRouteItemDbo is an item of an UNPROTECTED collection: the generic
// /v0/space/update_related route is the only authorization it gets.
type writeRouteItemDbo struct {
	dbo4linkage.WithRelatedAndIDs
}

func (v *writeRouteItemDbo) Validate() error { return nil }

func (v *writeRouteItemDbo) RelatedAndIDs() *dbo4linkage.WithRelatedAndIDs {
	return &v.WithRelatedAndIDs
}

type writeRouteModuleDbo struct{}

func (writeRouteModuleDbo) Validate() error { return nil }

var registerWriteRouteFactory = sync.OnceFunc(func() {
	facade4linkage.RegisterDboFactory(writeRouteModule, writeRouteColl, facade4linkage.NewDboFactory(
		func() facade4linkage.SpaceItemDboWithRelatedAndIDs { return new(writeRouteItemDbo) },
		func() dal4spaceus.SpaceModuleDbo { return new(writeRouteModuleDbo) },
	))
})

// newWriteRouteFixture provisions, directly in the store, a Space of the given
// type whose only member is writeRouteMember, with one metric and two items of
// an unprotected collection. No code path creates a system Space; this is the
// shape the platform may have provisioned in production.
func newWriteRouteFixture(t *testing.T, spaceType coretypes.SpaceType) dal.DB {
	t.Helper()
	registerWriteRouteFactory()
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	now := time.Now()
	spaceDbo := &dbo4spaceus.SpaceDbo{}
	spaceDbo.Type = spaceType
	spaceDbo.Title = "Write route space"
	spaceDbo.Status = dbmodels.StatusActive
	spaceDbo.UserIDs = []string{writeRouteMember}
	spaceDbo.CreatedBy = writeRouteMember
	spaceDbo.CreatedAt = now
	spaceDbo.UpdatedBy = writeRouteMember
	spaceDbo.UpdatedAt = now
	spaceDbo.Version = 1
	spaceDbo.Metrics = []*dbo4spaceus.SpaceMetric{{ID: "existing", Title: "Existing", Mode: "space", Type: "int"}}
	space := dbo4spaceus.NewSpaceEntryWithDbo(writeRouteSpaceID, spaceDbo)
	item := func(id string) dalrecord.Record {
		return dalrecord.NewRecordWithData(
			dbo4spaceus.NewSpaceModuleItemKey(writeRouteSpaceID, writeRouteModule, writeRouteColl, id),
			&writeRouteItemDbo{WithRelatedAndIDs: dbo4linkage.WithRelatedAndIDs{
				WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
			}})
	}
	module := dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey(writeRouteSpaceID, writeRouteModule), &writeRouteModuleDbo{})
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.InsertMulti(ctx, []dalrecord.Record{space.Record, module, item("source"), item("target")})
	}))
	return db
}

func loadWriteRouteSpace(t *testing.T, db dal.DB) *dbo4spaceus.SpaceDbo {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(writeRouteSpaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	return space.Data
}

func loadWriteRouteItem(t *testing.T, db dal.DB, id string) *writeRouteItemDbo {
	t.Helper()
	data := &writeRouteItemDbo{}
	rec := dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleItemKey(writeRouteSpaceID, writeRouteModule, writeRouteColl, id), data)
	require.NoError(t, db.Get(context.Background(), rec))
	return data
}

type writeRoute struct {
	name    string
	handler http.HandlerFunc
	url     string
	body    any
	// surface names how apicore renders the route's error: "ReturnJSON"
	// writes err.Error() as the body for a 401, "HandleError" wraps it in a
	// JSON envelope that names the rendering function.
	surface string
	// spaceWorker marks a route run by RunSpaceWorkerWithUserContext, which
	// reads the Space only inside the transaction. update_related runs through
	// RunModuleSpaceWorkerWithUserCtx, whose shared pre-transaction read
	// answers a MISSING Space with a not-found error (out of scope here).
	spaceWorker bool
	// written reports whether the route's write landed in the store.
	written func(t *testing.T, db dal.DB) bool
}

// refusalMessage returns the refusal text a route rendered, whatever its
// surface.
func refusalMessage(t *testing.T, route writeRoute, w *httptest.ResponseRecorder) string {
	t.Helper()
	if route.surface == "ReturnJSON" {
		return w.Body.String()
	}
	var envelope struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope), "body: %s", w.Body.String())
	return envelope.Error.Message
}

func writeRoutes() []writeRoute {
	return []writeRoute{
		{
			name:        "add_metric",
			handler:     httpPostAddMetric,
			surface:     "ReturnJSON",
			spaceWorker: true,
			url:         "/v0/space/add_metric?id=" + string(writeRouteSpaceID),
			body: facade4spaceus.AddSpaceMetricRequest{
				SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: writeRouteSpaceID},
				Metric:       dbo4spaceus.SpaceMetric{Title: "Added", Mode: "space", Type: "int"},
			},
			written: func(t *testing.T, db dal.DB) bool {
				return len(loadWriteRouteSpace(t, db).Metrics) == 2
			},
		},
		{
			name:        "remove_metrics",
			handler:     httpPostRemoveMetrics,
			surface:     "HandleError",
			spaceWorker: true,
			url:         "/v0/space/remove_metrics",
			body: dto4spaceus.SpaceMetricsRequest{
				SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: writeRouteSpaceID},
				Metrics:      []string{"existing"},
			},
			written: func(t *testing.T, db dal.DB) bool {
				return len(loadWriteRouteSpace(t, db).Metrics) == 0
			},
		},
		{
			name:    "update_related",
			handler: httpPostUpdateRelated,
			surface: "ReturnJSON",
			url:     "/v0/space/update_related",
			body: dto4linkage.UpdateRelatedRequest{
				SpaceItemRequest:    dto4spaceus.SpaceItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: writeRouteSpaceID}, ID: "source"},
				ModuleCollectionRef: coretypes.ModuleCollectionRef{ModuleID: writeRouteModule, Collection: writeRouteColl},
				UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{
					Related: []dbo4linkage.RelationshipItemRolesCommand{{
						ItemRef: dbo4linkage.NewItemRefSameSpace(writeRouteModule, writeRouteColl, "target"),
						Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}},
					}},
				},
			},
			written: func(t *testing.T, db dal.DB) bool {
				return len(loadWriteRouteItem(t, db, "source").Related) > 0
			},
		},
	}
}

func callWriteRoute(t *testing.T, db dal.DB, route writeRoute, userID string) (*httptest.ResponseRecorder, *writeCountingDB) {
	t.Helper()
	mockAuth(t, userID)
	counting := &writeCountingDB{DB: db}
	body, err := json.Marshal(route.body)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, route.url, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(facade.WithSneatDB(r.Context(), counting))
	w := httptest.NewRecorder()
	route.handler(w, r)
	return w, counting
}

func TestSpaceWriteRoutes_SystemSpaceNonMemberIsRefusedWithoutWrites(t *testing.T) {
	for _, route := range writeRoutes() {
		t.Run(route.name, func(t *testing.T) {
			db := newWriteRouteFixture(t, coretypes.SpaceTypeSystem)

			w, counting := callWriteRoute(t, db, route, writeRouteOutsider)

			require.Equal(t, http.StatusUnauthorized, w.Code, "body: %s", w.Body.String())
			require.Equal(t, dal4spaceus.ErrNotSpaceMember.Error(), refusalMessage(t, route, w))
			require.Zero(t, counting.writes, "a refused request must not write")
			require.False(t, route.written(t, db), "the system Space must be unchanged")
		})
	}
}

func TestSpaceWriteRoutes_SystemSpaceMemberIsAllowed(t *testing.T) {
	for _, route := range writeRoutes() {
		t.Run(route.name, func(t *testing.T) {
			db := newWriteRouteFixture(t, coretypes.SpaceTypeSystem)

			w, counting := callWriteRoute(t, db, route, writeRouteMember)

			require.Less(t, w.Code, 300, "body: %s", w.Body.String())
			require.NotZero(t, counting.writes)
			require.True(t, route.written(t, db), "a member's write must land")
		})
	}
}

// Ordinary Spaces keep the behaviour they had: a member writes, a non-member
// is refused with 401 and nothing is written.
func TestSpaceWriteRoutes_FamilySpaceUnchanged(t *testing.T) {
	for _, route := range writeRoutes() {
		t.Run(route.name, func(t *testing.T) {
			db := newWriteRouteFixture(t, coretypes.SpaceTypeFamily)

			w, counting := callWriteRoute(t, db, route, writeRouteOutsider)
			require.Equal(t, http.StatusUnauthorized, w.Code, "body: %s", w.Body.String())
			require.Zero(t, counting.writes)
			require.False(t, route.written(t, db))

			w, counting = callWriteRoute(t, db, route, writeRouteMember)
			require.Less(t, w.Code, 300, "body: %s", w.Body.String())
			require.NotZero(t, counting.writes)
			require.True(t, route.written(t, db))
		})
	}
}

// A personal Space is refused to a non-member like any other, and a blank
// user ID (whitespace only) never writes, on every route.
func TestSpaceWriteRoutes_PersonalSpaceAndBlankUserAreRefused(t *testing.T) {
	for _, route := range writeRoutes() {
		t.Run(route.name+"/personal", func(t *testing.T) {
			db := newWriteRouteFixture(t, coretypes.SpaceTypePersonal)

			w, counting := callWriteRoute(t, db, route, writeRouteOutsider)
			require.Equal(t, http.StatusUnauthorized, w.Code, "body: %s", w.Body.String())
			require.Zero(t, counting.writes)
			require.False(t, route.written(t, db))

			w, counting = callWriteRoute(t, db, route, writeRouteMember)
			require.Less(t, w.Code, 300, "body: %s", w.Body.String())
			require.NotZero(t, counting.writes)
			require.True(t, route.written(t, db))
		})
		t.Run(route.name+"/blank_user", func(t *testing.T) {
			db := newWriteRouteFixture(t, coretypes.SpaceTypeSystem)

			// sneat-go-core's apicore refuses a blank token UID with 401 before any
			// route code runs (it panicked before sneat-go-core a412ab9); the
			// facade-level refusal is TestSpaceWorkerParams_RequireSpaceMember/blank_*.
			w, counting := callWriteRoute(t, db, route, "  \t ")
			require.Equal(t, http.StatusUnauthorized, w.Code, "body: %s", w.Body.String())
			require.Contains(t, w.Body.String(), "auth token has a blank user ID")
			require.Zero(t, counting.writes)
			require.False(t, route.written(t, db))
		})
	}
}

// One fixed refusal. Every route refuses with the ErrNotSpaceMember text, for
// a system Space, a family Space and (where the runner reads the Space only in
// the transaction) a Space that does not exist. Routes that share a rendering
// surface answer with the same bytes.
func TestSpaceWriteRoutes_RefusalIsByteIdentical(t *testing.T) {
	bodies := map[string][]string{} // surface -> raw bodies
	labels := map[string][]string{}
	record := func(route writeRoute, label string, w *httptest.ResponseRecorder) {
		require.Equal(t, http.StatusUnauthorized, w.Code, "%s: %s", label, w.Body.String())
		require.Equal(t, dal4spaceus.ErrNotSpaceMember.Error(), refusalMessage(t, route, w), label)
		bodies[route.surface] = append(bodies[route.surface], w.Body.String())
		labels[route.surface] = append(labels[route.surface], label)
	}
	for _, spaceType := range []coretypes.SpaceType{coretypes.SpaceTypeSystem, coretypes.SpaceTypeFamily} {
		for _, route := range writeRoutes() {
			w, _ := callWriteRoute(t, newWriteRouteFixture(t, spaceType), route, writeRouteOutsider)
			record(route, string(spaceType)+"/"+route.name, w)
		}
	}
	for _, route := range writeRoutes() {
		if !route.spaceWorker {
			// update_related is skipped for a MISSING Space: its runner reads the
			// Space before the transaction and answers not-found (HTTP 500), not
			// this refusal. Tracked as Carbon F1 on sneat-co/sneat-core-modules#412.
			continue
		}
		w, _ := callWriteRoute(t, sneatcoretesting.NewMemoryDB(), route, writeRouteOutsider)
		record(route, "missing/"+route.name, w)
	}
	require.Len(t, bodies["ReturnJSON"], 5, "add_metric x3 + update_related x2")
	require.Len(t, bodies["HandleError"], 3, "remove_metrics x3")
	for surface, answers := range bodies {
		for i := range answers {
			require.Equal(t, answers[0], answers[i], "%s: %s answer differs from %s", surface, labels[surface][i], labels[surface][0])
		}
	}
}
