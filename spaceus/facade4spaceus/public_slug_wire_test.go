package facade4spaceus

import (
	"context"
	"encoding/json/v2"
	"net"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/firestore/apiv1/firestorepb"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// In-process wire server exercises the real SDK encoder and DataTo decoder.
// It binds no listening port and cannot reach a production database.
type publicSlugWireServer struct {
	firestorepb.UnimplementedFirestoreServer
	mu   sync.Mutex
	docs map[string]*firestorepb.Document
}

func (s *publicSlugWireServer) Commit(_ context.Context, req *firestorepb.CommitRequest) (*firestorepb.CommitResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	results := make([]*firestorepb.WriteResult, 0, len(req.Writes))
	for _, w := range req.Writes {
		doc := proto.Clone(w.GetUpdate()).(*firestorepb.Document)
		doc.CreateTime, doc.UpdateTime = timestamppb.Now(), timestamppb.Now()
		s.docs[doc.Name] = doc
		results = append(results, &firestorepb.WriteResult{UpdateTime: doc.UpdateTime})
	}
	return &firestorepb.CommitResponse{WriteResults: results, CommitTime: timestamppb.Now()}, nil
}
func (s *publicSlugWireServer) BatchGetDocuments(req *firestorepb.BatchGetDocumentsRequest, stream firestorepb.Firestore_BatchGetDocumentsServer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range req.Documents {
		if err := stream.Send(&firestorepb.BatchGetDocumentsResponse{Result: &firestorepb.BatchGetDocumentsResponse_Found{Found: proto.Clone(s.docs[name]).(*firestorepb.Document)}, ReadTime: timestamppb.Now()}); err != nil {
			return err
		}
	}
	return nil
}

func TestRetainedSpaceSlugNativeDecodeAndOrdinaryMutation(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	wire := &publicSlugWireServer{docs: map[string]*firestorepb.Document{}}
	firestorepb.RegisterFirestoreServer(server, wire)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, err := grpc.NewClient("passthrough:///slug-wire", grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client, err := firestore.NewClient(ctx, "demo-slug-wire", option.WithGRPCConn(conn), option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	space := newSpaceForPublicSlug("retained", testUserID)
	ref := client.Doc("spaces/retained")
	_, err = ref.Set(ctx, space.Data)
	require.NoError(t, err)
	// Seed the historical wire shape, without reading or parsing its opaque text.
	wire.mu.Lock()
	wire.docs[ref.Path].Fields["publicSlug"] = &firestorepb.Value{ValueType: &firestorepb.Value_MapValue{MapValue: &firestorepb.MapValue{Fields: map[string]*firestorepb.Value{
		"namespace": {ValueType: &firestorepb.Value_StringValue{StringValue: "communitycentrum:space"}},
		"slug":      {ValueType: &firestorepb.Value_StringValue{StringValue: "old-hall"}},
	}}}}
	wire.mu.Unlock()
	snapshot, err := ref.Get(ctx)
	require.NoError(t, err)
	var decoded dbo4spaceus.SpaceDbo
	require.NoError(t, snapshot.DataTo(&decoded))
	require.NoError(t, decoded.Validate())
	require.NotNil(t, decoded.PublicSlug)
	require.Equal(t, slugs.Namespace{}, decoded.PublicSlug.Scope)
	require.Equal(t, slugs.Slug("old-hall"), decoded.PublicSlug.Slug)
	var fromJSON dbo4spaceus.SpaceDbo
	require.NoError(t, json.Unmarshal([]byte(`{"title":"retained","publicSlug":{"namespace":"communitycentrum:space","slug":"old-hall"}}`), &fromJSON))
	require.Equal(t, slugs.Namespace{}, fromJSON.PublicSlug.Scope)

	db := sneatcoretesting.NewMemoryDB()
	retained := dbo4spaceus.NewSpaceEntryWithDbo("retained", &decoded)
	manager := newUserForRename(testUserID, retained, const4contactus.SpaceMemberRoleOwner)
	insertPublicSlugFixtures(t, db, retained.Record, manager.Record)
	member := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), testUserID)
	_, err = GetSpace(member, "retained")
	require.NoError(t, err)
	updated, err := UpdateSpaceTitle(member, dto4spaceus.UpdateSpaceTitleRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "retained"}, Title: "ordinary update"})
	require.NoError(t, err)
	require.Equal(t, "ordinary update", updated.Data.Title)
	require.Equal(t, slugs.Namespace{}, updated.Data.PublicSlug.Scope)
	require.Equal(t, slugs.Slug("old-hall"), updated.Data.PublicSlug.Slug)
	// Slug operations refuse stale metadata; they never reset it automatically.
	_, err = ClaimPublicSlug(member, dto4spaceus.ClaimPublicSlugRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "retained"}, Namespace: publicSlugNamespace, Slug: "new-hall"})
	require.ErrorIs(t, err, facade.ErrBadRequest)
	_, err = RenamePublicSlug(member, dto4spaceus.RenamePublicSlugRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "retained"}, Namespace: publicSlugNamespace, NewSlug: "new-hall"})
	require.ErrorIs(t, err, facade.ErrBadRequest)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := slugs.Claim(ctx, tx, publicSlugNamespace, "old-hall", "retained", dbo4spaceus.PublicSlugTargetKind)
		return err
	}))
	_, err = ResolvePublicSlug(ctx, db, publicSlugNamespace, "old-hall")
	require.ErrorIs(t, err, facade.ErrBadRequest)
	// Fresh records use only the new field and round-trip the typed scope.
	fresh := newSpaceForPublicSlug("fresh", testUserID)
	fresh.Data.PublicSlug = &dbo4spaceus.PublicSlugInfo{Scope: publicSlugNamespace, Slug: "new-hall"}
	freshRef := client.Doc("spaces/fresh")
	_, err = freshRef.Set(ctx, fresh.Data)
	require.NoError(t, err)
	snapshot, err = freshRef.Get(ctx)
	require.NoError(t, err)
	var freshDecoded dbo4spaceus.SpaceDbo
	require.NoError(t, snapshot.DataTo(&freshDecoded))
	require.Equal(t, publicSlugNamespace, freshDecoded.PublicSlug.Scope)
	fields := snapshot.Data()["publicSlug"].(map[string]any)
	require.Contains(t, fields, "scope")
	require.NotContains(t, fields, "namespace")
}
