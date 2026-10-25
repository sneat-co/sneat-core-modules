package dbo4aicloud

import (
	"context"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The fake accepts real Firestore SDK writes and deliberately enforces the
// server's no-nested-arrays rule. It returns the committed protobuf through
// the SDK's BatchGet decoding path, without a process or network service.
type callWireServer struct {
	firestorepb.UnimplementedFirestoreServer
	mu   sync.Mutex
	docs map[string]*firestorepb.Document
}

func (s *callWireServer) Commit(_ context.Context, req *firestorepb.CommitRequest) (*firestorepb.CommitResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.docs == nil {
		s.docs = make(map[string]*firestorepb.Document)
	}
	results := make([]*firestorepb.WriteResult, 0, len(req.Writes))
	for _, write := range req.Writes {
		doc := write.GetUpdate()
		if doc == nil {
			return nil, status.Error(codes.InvalidArgument, "expected document update")
		}
		for _, value := range doc.Fields {
			if nestedArray(value, false) {
				return nil, status.Error(codes.InvalidArgument, "nested arrays are not supported")
			}
		}
		stored := proto.Clone(doc).(*firestorepb.Document)
		stored.CreateTime, stored.UpdateTime = timestamppb.Now(), timestamppb.Now()
		s.docs[stored.Name] = stored
		results = append(results, &firestorepb.WriteResult{UpdateTime: stored.UpdateTime})
	}
	return &firestorepb.CommitResponse{WriteResults: results, CommitTime: timestamppb.Now()}, nil
}

func nestedArray(value *firestorepb.Value, insideArray bool) bool {
	if array := value.GetArrayValue(); array != nil {
		if insideArray {
			return true
		}
		for _, item := range array.Values {
			if nestedArray(item, true) {
				return true
			}
		}
	}
	if m := value.GetMapValue(); m != nil {
		for _, item := range m.Fields {
			if nestedArray(item, false) {
				return true
			}
		}
	}
	return false
}

func (s *callWireServer) BatchGetDocuments(req *firestorepb.BatchGetDocumentsRequest, stream firestorepb.Firestore_BatchGetDocumentsServer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range req.Documents {
		doc := s.docs[name]
		if doc == nil {
			if err := stream.Send(&firestorepb.BatchGetDocumentsResponse{Result: &firestorepb.BatchGetDocumentsResponse_Missing{Missing: name}, ReadTime: timestamppb.Now()}); err != nil {
				return err
			}
			continue
		}
		if err := stream.Send(&firestorepb.BatchGetDocumentsResponse{Result: &firestorepb.BatchGetDocumentsResponse_Found{Found: proto.Clone(doc).(*firestorepb.Document)}, ReadTime: timestamppb.Now()}); err != nil {
			return err
		}
	}
	return nil
}

func TestQuestionCallFirestoreSDKMoneyCounterWire(t *testing.T) {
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
	client, err := firestore.NewClient(ctx, "demo-call-wire", option.WithGRPCConn(conn), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	month := CounterPath{Segments: []CounterSegment{{Collection: "months", ID: "2026-10"}}}
	global := CounterPath{Segments: []CounterSegment{{Collection: "global", ID: "2026-10"}}}
	for _, tc := range []struct {
		name  string
		paths []CounterPath
		paid  *CallPaidMoney
		free  *CallFreeMoney
	}{
		{"paid", []CounterPath{month}, &CallPaidMoney{Fence: []CounterSegment{{Collection: "fences", ID: "a"}}, Mode: "test", ModelID: "model", BoundID: "bound", BasisRevision: 1, MaxMicroEUR: 10, State: "reserved"}, nil},
		{"free", []CounterPath{month, global}, nil, &CallFreeMoney{Settings: []CounterSegment{{Collection: "settings", ID: "a"}}, SettingsRevision: 1, ModelID: "model", BoundID: "bound", MaxMicroEUR: 10, State: "reserved"}},
		{"count-only legacy", nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := strings.ReplaceAll(tc.name, " ", "-")
			call := QuestionCallDbo{V: CallVersion, CallID: id, GenerationID: "q:1", Generation: 1, QuestionID: "q", Product: "datatug", UserID: "u", AccountID: "a", AdmissionPeriodID: "2026-10", AdmittedAt: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC), CountCounter: []CounterSegment{{Collection: "counts", ID: "a"}}, DayCounter: []CounterSegment{{Collection: "days", ID: "d"}}, MoneyCounters: tc.paths, PaidMoney: tc.paid, FreeMoney: tc.free, Intent: AdmissionIntent{Kind: "chat", Weight: 1, MoneyRequired: tc.paid != nil || tc.free != nil, ResetsAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}, WeightAdded: 1, QuestionAdded: true}
			if err := call.Validate(); err != nil {
				t.Fatal(err)
			}
			ref := client.Doc(InfrastructureKey(QuestionCallCollection, id).String())
			if _, err := ref.Set(ctx, &call); err != nil {
				t.Fatal(err)
			}
			snapshot, err := ref.Get(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var got QuestionCallDbo
			if err := snapshot.DataTo(&got); err != nil {
				t.Fatal(err)
			}
			if err := got.Validate(); err != nil || !reflect.DeepEqual(got.MoneyCounters, tc.paths) {
				t.Fatalf("decoded paths=%+v want=%+v validation=%v", got.MoneyCounters, tc.paths, err)
			}
			wire.mu.Lock()
			value := wire.docs[ref.Path].Fields["moneyCounters"]
			wire.mu.Unlock()
			if len(tc.paths) == 0 {
				if value != nil && value.GetArrayValue() != nil {
					t.Fatal("old count-only record acquired money paths")
				}
				return
			}
			array := value.GetArrayValue()
			if array == nil || len(array.Values) != len(tc.paths) {
				t.Fatalf("money counters are not the expected outer array: %v", value)
			}
			for i, item := range array.Values {
				segments := item.GetMapValue().Fields["segments"].GetArrayValue()
				if segments == nil || len(segments.Values) != len(tc.paths[i].Segments) {
					t.Fatalf("money path %d was not a map containing segments", i)
				}
			}
		})
	}
}
