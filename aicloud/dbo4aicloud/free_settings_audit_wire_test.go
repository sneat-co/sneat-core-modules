// Copyright 2026 Sneat.app

package dbo4aicloud

import (
	"context"
	"net"
	"reflect"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

func TestFreeSettingsAuditFirestoreSDKWire(t *testing.T) {
	// Reuse the existing callWireServer's real SDK Commit/BatchGet protobuf path;
	// it rejects nested arrays and never opens a network service.
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	wire := &callWireServer{}
	firestorepb.RegisterFirestoreServer(server, wire)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client, err := firestore.NewClient(ctx, "demo-free-settings-audit", option.WithGRPCConn(conn), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	audit := FreeSettingsAuditDbo{
		V: FreeSettingsAuditVersion, OperationID: "00000000-0000-4000-8000-000000000001",
		Intent: "update", Mode: "test", Product: "datatug", ActorID: "verified-founder",
		At:               time.Date(2026, 10, 6, 7, 9, 10, 123456000, time.UTC),
		ExpectedRevision: 1, CommittedRevision: 2,
		Previous: FreeSettingsAmounts{FirstMicroEUR: 20, LaterMicroEUR: 10, GlobalMicroEUR: 100},
		Next:     FreeSettingsAmounts{FirstMicroEUR: 0, LaterMicroEUR: 0, GlobalMicroEUR: 0},
		Digest:   "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	audit.RecordDigest = audit.IntegrityDigest()
	if err := audit.Validate(); err != nil {
		t.Fatal(err)
	}
	ref := client.Collection("fakeFreeSettings").Doc("p").Collection(FreeSettingsAuditCollection).Doc("v1-opaque")
	if _, err := ref.Set(ctx, &audit); err != nil {
		t.Fatal(err)
	}
	snapshot, err := ref.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got FreeSettingsAuditDbo
	if err := snapshot.DataTo(&got); err != nil {
		t.Fatal(err)
	}
	computed := got.IntegrityDigest()
	if err := got.Validate(); err != nil || computed != got.RecordDigest || !reflect.DeepEqual(got, audit) {
		t.Fatalf("decoded audit = %+v, validation=%v", got, err)
	}
	wire.mu.Lock()
	stored := wire.docs[ref.Path]
	wire.mu.Unlock()
	if stored == nil || stored.Fields["at"].GetTimestampValue() == nil || stored.Fields["previous"].GetMapValue() == nil || stored.Fields["next"].GetMapValue() == nil {
		t.Fatalf("audit lost its timestamp or value snapshots: %v", stored)
	}
}
