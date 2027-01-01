//go:build integration

package facade4invitus

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo2firestore"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

func TestReservedInviteFirestoreEmulatorOneEnvelope(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and demo project required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing a non-local or non-demo Firestore endpoint")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	db := dalgo2firestore.NewDatabase("(default)", client)
	user := facade.NewContextWithUserID(ctx, "inviter-uid")
	_, _, id, request := reservedInviteFixture(t)
	request.Invite.TargetIDs[0] = "goal-" + id
	fault := &reservedInviteFaultDB{DB: db, lose: true}
	s := NewService(fault)
	response, err := s.CreateMassInviteWithID(user, id, request, remoteClientInfo)
	require.Error(t, err, "the committed reply must actually be lost")
	require.Empty(t, response.Invite.ID)
	ref := client.Collection("ext").Doc("invitus").Collection(InvitesCollection).Doc(id)
	first, err := ref.Get(ctx)
	require.NoError(t, err, "lost reply must follow an actual Firestore commit")
	recovered, err := s.CreateMassInviteWithID(user, id, request, remoteClientInfo)
	require.NoError(t, err)
	require.Equal(t, id, recovered.Invite.ID)
	after, err := ref.Get(ctx)
	require.NoError(t, err)
	require.True(t, reflect.DeepEqual(first.Data(), after.Data()), "acknowledgement rewrote original Firestore data")
	_, err = s.SetInviteStatus(user, id, dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent, WithInlineMessageID("recorded-inline-delivery"))
	require.NoError(t, err)
	withDelivery, err := ref.Get(ctx)
	require.NoError(t, err)
	inlineReplay, err := s.CreateMassInviteWithID(user, id, request, remoteClientInfo)
	require.NoError(t, err)
	require.Equal(t, "recorded-inline-delivery", inlineReplay.Invite.Data.InlineMessageID)
	stillDelivered, err := ref.Get(ctx)
	require.NoError(t, err)
	require.True(t, reflect.DeepEqual(withDelivery.Data(), stillDelivered.Data()), "recovery changed the existing inline delivery")

	for _, same := range []bool{true, false} {
		name := "equal concurrent insert"
		if !same {
			name = "different concurrent insert"
		}
		t.Run(name, func(t *testing.T) {
			id, err := NewMassInviteID()
			require.NoError(t, err)
			var wait sync.WaitGroup
			ids := make([]string, 2)
			errs := make([]error, 2)
			start := make(chan struct{})
			for i := range 2 {
				wait.Add(1)
				go func(i int) {
					defer wait.Done()
					<-start
					input := request
					if !same && i == 1 {
						input.Invite.Message = "A different immutable request"
					}
					r, e := NewService(db).CreateMassInviteWithID(user, id, input, remoteClientInfo)
					ids[i], errs[i] = r.Invite.ID, e
				}(i)
			}
			close(start)
			wait.Wait()
			if same {
				require.NoError(t, errs[0])
				require.NoError(t, errs[1])
				require.Equal(t, []string{id, id}, ids)
			} else {
				require.NotEqual(t, errs[0] == nil, errs[1] == nil, "exactly one binding must win")
				for _, err := range errs {
					if err != nil {
						require.True(t, errors.Is(err, ErrReservedInviteConflict), err)
					}
				}
			}
		})
	}
	// Two servers that go by different rules make one invite, in either form.
	t.Run("concurrent insert under two rules", func(t *testing.T) {
		unique, err := NewMassInviteID()
		require.NoError(t, err)
		once := request
		once.Invite.TargetType, once.Invite.TargetIDs = dbo4invitus.TargetTypeCMGroup, []string{"group-" + unique, "inviter-uid"}
		codes := InviteCodes{Max: 2, Of: func(length, n int) string {
			if length == dbo4invitus.LongInviteIDLength {
				return "mi_" + dbo4invitus.DerivedCode([]byte(unique), 32, strconv.Itoa(n))
			}
			return dbo4invitus.DerivedCode([]byte(unique), length, strconv.Itoa(n))
		}}
		onDB := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), "inviter-uid")
		rules := []dbo4invitus.CodeRule{longRule, shortRule, longRule, shortRule}
		ids, errs := make([]string, len(rules)), make([]error, len(rules))
		start := make(chan struct{})
		var wait sync.WaitGroup
		for i, rule := range rules {
			wait.Go(func() {
				<-start
				mine := codes
				mine.Rule = rule
				response, err := CreateMassInviteOnce(onDB, mine, once, remoteClientInfo)
				ids[i], errs[i] = response.Invite.ID, err
			})
		}
		close(start)
		wait.Wait()
		for i := range rules {
			require.NoError(t, errs[i])
			require.Equal(t, ids[0], ids[i])
		}
		codes.Rule = longRule
		stored, err := codes.Find(onDB, db, once.Invite)
		require.NoError(t, err)
		require.Len(t, stored, 1)
	})

	// A successful retry is never permission to revive an envelope after its
	// provider lifecycle changes. Compare real persisted timestamps and fields.
	_, err = ref.Update(ctx, []firestore.Update{{Path: "status", Value: string(dbo4invitus.InviteStatusExpired)}, {Path: "attempts", Value: int64(3)}})
	require.NoError(t, err)
	terminal, err := ref.Get(ctx)
	require.NoError(t, err)
	replay, err := s.CreateMassInviteWithID(user, id, request, remoteClientInfo)
	require.NoError(t, err)
	require.Equal(t, dbo4invitus.InviteStatusExpired, replay.Invite.Data.Status)
	unchanged, err := ref.Get(ctx)
	require.NoError(t, err)
	require.True(t, reflect.DeepEqual(terminal.Data(), unchanged.Data()), "terminal replay mutated the envelope")
}
