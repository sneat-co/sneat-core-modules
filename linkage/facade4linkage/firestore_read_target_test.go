package facade4linkage

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/firestore/apiv1/firestorepb"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Only the SDK's transport is local. Get and DataTo use the real Firestore
// document decoder, including its promoted embedded-field handling.
type relationshipDecodeWire struct {
	firestorepb.UnimplementedFirestoreServer
}

func (*relationshipDecodeWire) BatchGetDocuments(request *firestorepb.BatchGetDocumentsRequest, stream firestorepb.Firestore_BatchGetDocumentsServer) error {
	return stream.Send(&firestorepb.BatchGetDocumentsResponse{
		Result: &firestorepb.BatchGetDocumentsResponse_Found{Found: &firestorepb.Document{
			Name: request.Documents[0], CreateTime: timestamppb.Now(), UpdateTime: timestamppb.Now(), Fields: map[string]*firestorepb.Value{
				"userID": {ValueType: &firestorepb.Value_StringValue{StringValue: "native-owner"}},
				"relatedIDs": {ValueType: &firestorepb.Value_ArrayValue{ArrayValue: &firestorepb.ArrayValue{Values: []*firestorepb.Value{
					{ValueType: &firestorepb.Value_StringValue{StringValue: dbo4linkage.NoRelatedID}},
				}}}},
				"related": {ValueType: &firestorepb.Value_MapValue{MapValue: &firestorepb.MapValue{Fields: map[string]*firestorepb.Value{}}}},
			},
		}}, ReadTime: timestamppb.Now(),
	})
}

type relationshipDecodeTx struct {
	dal.ReadwriteTransaction
	snapshot *firestore.DocumentSnapshot
	stop     error
	loaded   *dbo4linkage.WithRelatedAndIDsAndUserID
	gets     int
}

func (tx *relationshipDecodeTx) Get(_ context.Context, rec record.Record) error {
	if rec.Key().Parent() == nil {
		if spaceData, ok := rec.Data().(*dbo4spaceus.SpaceDbo); ok {
			spaceData.Type = coretypes.SpaceTypeTeam
			spaceData.Title = "Test Space"
		}
		return nil
	}
	tx.gets++
	if err := tx.snapshot.DataTo(rec.Data()); err != nil {
		return err
	}
	if loaded, ok := rec.Data().(*dbo4linkage.WithRelatedAndIDsAndUserID); ok {
		tx.loaded = loaded
	}
	return tx.stop // Stop before any mutation; a real decoder panic cannot hide here.
}

type relationshipDecodeDB struct {
	dal.DB
	tx *relationshipDecodeTx
}

func (db relationshipDecodeDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, _ ...dal.TransactionOption) error {
	return work(ctx, db.tx)
}

func TestRelationshipReadTargetsDecodeActualFirestoreFields(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	firestorepb.RegisterFirestoreServer(server, &relationshipDecodeWire{})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, err := grpc.NewClient("passthrough:///relationship-decode", grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client, err := firestore.NewClient(ctx, "demo-linkage-decode", option.WithGRPCConn(conn), option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	snapshot, err := client.Doc("spaces/space/ext/wire/items/source").Get(ctx)
	require.NoError(t, err)
	source := dbo4linkage.ItemRef{ExtID: "wire", Collection: "items", ItemID: "source"}
	target := dbo4linkage.ItemRef{ExtID: "wire", Collection: "items", ItemID: "target"}
	command := dbo4linkage.RelationshipItemRolesCommand{ItemRef: target, Add: &dbo4linkage.RolesCommand{RolesOfItem: []string{"reader"}}}
	request := dto4linkage.UpdateRelatedFieldRequest{Related: []dbo4linkage.RelationshipItemRolesCommand{command}}
	stop := errors.New("stop after SDK decode, before linkage mutation")
	for name, run := range map[string]func(*relationshipDecodeTx) error{
		"source": func(tx *relationshipDecodeTx) error {
			_, err := txUpdateItemRelationships(ctx, tx, nil, dto4linkage.UpdateItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space"}, ItemRef: source})
			return err
		},
		"reciprocal": func(tx *relationshipDecodeTx) error {
			_, err := UpdateRelatedItemTx(ctx, tx, time.Now(), "actor", "space", source, command)
			return err
		},
		"batch target": func(tx *relationshipDecodeTx) error {
			_, err := UpdateRelatedFields(ctx, tx, time.Now(), "actor", "space", source, request,
				&dbo4linkage.WithRelatedAndIDsAndUserID{WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{}}, func([]update.Update) {})
			return err
		},
		"legacy repair": func(tx *relationshipDecodeTx) error {
			related := make(dbo4linkage.RelatedModules)
			item := dbo4linkage.GetRelatedItemByRef(related, source, true)
			item.RolesToItem = dbo4linkage.RelationshipRoles{"reader": {}}
			userCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, relationshipDecodeDB{DB: sneatcoretesting.NewMemoryDB(), tx: tx}), "actor")
			return updateItemWithLatestRelationshipsFromRelatedItem(userCtx, "space", source, target, related)
		},
	} {
		t.Run(name, func(t *testing.T) {
			tx := &relationshipDecodeTx{snapshot: snapshot, stop: stop}
			var err error
			require.NotPanics(t, func() { err = run(tx) })
			require.ErrorIs(t, err, stop)
			require.Equal(t, 1, tx.gets)
			require.NotNil(t, tx.loaded.WithRelatedAndIDs)
			require.Equal(t, "native-owner", tx.loaded.UserID)
			require.Equal(t, []string{dbo4linkage.NoRelatedID}, tx.loaded.RelatedIDs)
			require.Empty(t, tx.loaded.Related)
			require.Nil(t, tx.loaded.ACL, "loading a Space target must not synthesize record authority")
		})
	}
}
