//go:build integration

package roomcode4invitus

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo2firestore"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"google.golang.org/api/option"
)

// The rules of a room code on a real Firestore: the stored fields, the reading
// back, two writers at once, and the text for a missing invite.
func TestRoomCodeOnFirestoreEmulator(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and demo project required")
	}
	if !strings.HasPrefix(host, "127.0.0.1:") || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing a non-local or non-demo Firestore endpoint")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	want(t, err, nil)
	defer func() { _ = client.Close() }()
	db := dalgo2firestore.NewDatabase("(default)", client)
	s := NewService(db, nil)
	fresh := func() CreateRequest {
		code, err := NewCode()
		want(t, err, nil)
		return CreateRequest{Room: Room{room.TargetType, "game-" + code}, Code: code, HostUserID: "host", Limit: 3,
			Expires: time.Now().Add(time.Hour), Client: dbmodels.RemoteClientInfo{HostOrApp: "hextlers", RemoteAddr: "room-server"}}
	}
	fields := func(code string) []string {
		doc, err := client.Collection("ext").Doc("invitus").Collection("invites").Doc(code).Get(ctx)
		want(t, err, nil)
		var names []string
		for name := range doc.Data() {
			names = append(names, name)
		}
		slices.Sort(names)
		return names
	}

	request := fresh()
	_, err = s.Create(ctx, request)
	want(t, err, nil)
	approved := []string{"channel", "composeOnly", "created", "createdAt", "expires", "from", "fromUserID", "limit", "messageID",
		"product", "status", "targetIDs", "targetType", "to", "toSpaceContactId", "type"}
	if got := fields(request.Code); !slices.Equal(got, approved) {
		t.Fatalf("stored fields: %v", got)
	}
	_, err = s.Find(ctx, room.TargetType, request.Code)
	want(t, err, nil)
	want(t, s.Accept(ctx, request.Room, request.Code, 1), nil)
	want(t, s.Revoke(ctx, request.Room, request.Code), nil)
	want(t, s.Accept(ctx, request.Room, request.Code, 2), ErrUnknown)
	if got := fields(request.Code); !slices.Equal(got, append([]string{"acceptedCount"}, slices.Insert(slices.Clone(approved), 10, "revoked")...)) {
		t.Fatalf("stored fields: %v", got)
	}

	_, hidden := facade4invitus.GetPersonalInviteByID(ctx, db, request.Code)
	_, absent := facade4invitus.GetPersonalInviteByID(ctx, db, "222222")
	if !record.IsNotFound(absent) || strings.ReplaceAll(hidden.Error(), request.Code, "222222") != absent.Error() {
		t.Fatalf("Firestore tells them apart:\n%v\n%v", hidden, absent)
	}

	// One player in two tabs, and another player, ask at the same moment. None
	// of them can have read the codes of the others.
	for i := range 3 {
		crowd := Room{room.TargetType, fmt.Sprint("crowd", i)}
		var ids [3]string
		var wg sync.WaitGroup
		for j, inviter := range []string{"host", "host", "ann"} {
			wg.Go(func() {
				invite, err := s.Open(ctx, OpenRequest{Room: crowd, InviterUserID: inviter, Limit: 3, Expires: time.Now().Add(time.Hour), Client: request.Client})
				if err != nil {
					t.Error(err)
					return
				}
				ids[j] = invite.ID
			})
		}
		wg.Wait()
		codes, err := s.List(ctx, crowd, "")
		want(t, err, nil)
		if ids[0] != ids[1] || ids[0] == ids[2] || len(codes) != 2 {
			t.Fatalf("codes %v, %d stored", ids, len(codes))
		}
		// Each code counts its own people.
		want(t, s.Joined(ctx, crowd, ids[0], 1), nil)
		want(t, s.Joined(ctx, crowd, ids[2], 2), nil)
		next, err := s.Open(ctx, OpenRequest{Room: crowd, InviterUserID: "host", Limit: 3, Expires: time.Now().Add(time.Hour), Client: request.Client, Replaced: ids[0]})
		want(t, err, nil)
		want(t, s.Joined(ctx, crowd, ids[0], 2), nil) // late news
		want(t, s.End(ctx, crowd, "ann"), nil)
		codes, err = s.List(ctx, crowd, "")
		want(t, err, nil)
		got := map[string]string{}
		for _, code := range codes {
			got[code.ID] = fmt.Sprint(code.State, code.Data.AcceptedCount)
		}
		if len(got) != 3 || got[ids[0]] != "ended2" || got[ids[2]] != "ended2" || got[next.ID] != "works0" {
			t.Fatalf("%v", got)
		}
		// Only a wish to share again makes a code after the end, also from two tabs.
		share := OpenRequest{Room: crowd, InviterUserID: "ann", Limit: 3, Expires: time.Now().Add(time.Hour), Client: request.Client}
		ended, err := s.Open(ctx, share)
		want(t, err, ErrEnded)
		if ended.ID != ids[2] || ended.State != Ended {
			t.Fatalf("%s %s", ended.ID, ended.State)
		}
		share.Restarted = ended.ID
		var again [2]Invite
		for j := range again {
			wg.Go(func() {
				var err error
				if again[j], err = s.Open(ctx, share); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if again[0].ID != again[1].ID || again[0].ID == ended.ID || again[0].State != Works {
			t.Fatalf("%+v", again)
		}
	}
	for range 2 { // The emulator needs seconds to settle each conflict.
		request, rival := fresh(), fresh()
		rival.Code = request.Code
		var errs [2]error
		var accepted error
		both := func(a, b func()) {
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); a() }()
			go func() { defer wg.Done(); b() }()
			wg.Wait()
		}
		both(func() { _, errs[0] = s.Create(ctx, request) }, func() { _, errs[1] = s.Create(ctx, rival) })
		winner := request.Room
		if errs[0] != nil {
			errs[0], errs[1], winner = errs[1], errs[0], rival.Room
		}
		if errs[0] != nil || !errors.Is(errs[1], ErrTaken) {
			t.Fatalf("two writers of one code: %v and %v", errs[0], errs[1])
		}
		both(func() { accepted = s.Accept(ctx, winner, request.Code, 1) }, func() { want(t, s.Revoke(ctx, winner, request.Code), nil) })
		entry := facade4invitus.NewMassInviteEntry(request.Code)
		want(t, db.Get(ctx, entry.Record), nil)
		if entry.Data.Status != dbo4invitus.InviteStatusRevoked || (accepted == nil) != (entry.Data.AcceptedCount == 1) {
			t.Fatalf("accept said %v, the invite has %d guests", accepted, entry.Data.AcceptedCount)
		}
	}
}
