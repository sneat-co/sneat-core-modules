package facade4aicloud

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/aicloud"
)

func TestPreparedAdmissionSnapshotsGuardKeysAndFingerprintBeforeRetry(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func() (*fixture, func() error, func() bool)
	}{
		{name: "paid", make: func() (*fixture, func() error, func() bool) {
			f := newFixture(t)
			seedPaidMonth(f, "2026-10", 200, 0, 0)
			req := paidRequest("u1", "q1", "paid-snapshot", 10)
			original := *req.Prepared
			run := f.s.run
			f.s.run = func(ctx context.Context, worker dal.RWTxWorker) error {
				req.CountKey.ID = "redirected-count"
				req.MoneyCounterKeys[0].ID = "redirected-money"
				req.PaidMoney.CounterKey.ID = "redirected-bound"
				req.PaidMoney.FenceKey.ID = "redirected-fence"
				req.Prepared.BodySHA256 = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
				req.PaidMoney.Prepared.BodySHA256 = req.Prepared.BodySHA256
				return run(ctx, worker)
			}
			return f, func() error { _, err := f.s.Admit(f.ctx, req); return err }, func() bool {
				call, found := f.call("paid-snapshot")
				return found && call.Intent.Prepared.BodySHA256 == original.BodySHA256 &&
					paidMonth(f, "2026-10").OutstandingMicroEUR == 10
			}
		}},
		{name: "free", make: func() (*fixture, func() error, func() bool) {
			f := newFixture(t)
			seedFreeSettings(f, 100, 50, 100)
			req := freeMoneyRequest("u1", "q1", "free-snapshot", 10)
			req.Free = &aicloud.FreeAllowances{FirstMonth: 10, LaterMonths: 5}
			original := *req.Prepared
			run := f.s.run
			f.s.run = func(ctx context.Context, worker dal.RWTxWorker) error {
				req.CountKey.ID = "redirected-count"
				req.MoneyCounterKeys[0].ID = "redirected-person-ref"
				req.MoneyCounterKeys[1].ID = "redirected-global-ref"
				req.FreeMoney.SettingsKey.ID = "redirected-settings"
				req.FreeMoney.PersonCounterKey.ID = "redirected-person"
				req.FreeMoney.GlobalCounterKey.ID = "redirected-global"
				req.Prepared.BodySHA256 = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
				req.FreeMoney.Prepared.BodySHA256 = req.Prepared.BodySHA256
				req.Free.FirstMonth = 900
				return run(ctx, worker)
			}
			return f, func() error { _, err := f.s.Admit(f.ctx, req); return err }, func() bool {
				call, found := f.call("free-snapshot")
				return found && call.Intent.Prepared.BodySHA256 == original.BodySHA256 && call.Intent.FreeFirstMonth == 10 &&
					freeMonth(f, freeGlobalKey("2026-10")).OutstandingMicroEUR == 10
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, admit, unchanged := tc.make()
			if err := admit(); err != nil {
				t.Fatal(err)
			}
			if !unchanged() {
				t.Fatal("admission was redirected after snapshot")
			}
		})
	}
}

func TestPreparedAdmissionRefusesChangedBoundAndLegacyNewChat(t *testing.T) {
	f := newFixture(t)
	r := paidRequest("u1", "q1", "call", 10)
	r.PaidMoney.Prepared.BodySHA256 = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	if _, err := f.s.Admit(f.ctx, r); err == nil {
		t.Fatal("different priced body admitted")
	}
	r = paidRequest("u1", "q1", "call", 10)
	r.Prepared = nil
	if _, err := f.s.Admit(f.ctx, r); err == nil {
		t.Fatal("new guarded chat with no fingerprint admitted")
	}
	r = paidRequest("u1", "q1", "", 10)
	if _, err := f.s.Admit(f.ctx, r); err == nil {
		t.Fatal("prepared call with store-created ID admitted")
	}
}

func TestPreparedAdmissionSnapshotsFailClosedOnMalformedReferencesAndBounds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		make   func() aicloud.AdmitRequest
		change func(*aicloud.AdmitRequest)
	}{
		{"count key", func() aicloud.AdmitRequest { return paidRequest("u1", "q1", "call", 10) },
			func(r *aicloud.AdmitRequest) { r.CountKey.ID = "" }},
		{"money counter", func() aicloud.AdmitRequest { return paidRequest("u1", "q1", "call", 10) },
			func(r *aicloud.AdmitRequest) { r.MoneyCounterKeys[0].ID = "" }},
		{"paid fence", func() aicloud.AdmitRequest { return paidRequest("u1", "q1", "call", 10) },
			func(r *aicloud.AdmitRequest) { r.PaidMoney.FenceKey.ID = "" }},
		{"paid counter", func() aicloud.AdmitRequest { return paidRequest("u1", "q1", "call", 10) },
			func(r *aicloud.AdmitRequest) { r.PaidMoney.CounterKey.ID = "" }},
		{"free settings", func() aicloud.AdmitRequest { return freeMoneyRequest("u1", "q1", "call", 10) },
			func(r *aicloud.AdmitRequest) { r.FreeMoney.SettingsKey.ID = "" }},
		{"free person", func() aicloud.AdmitRequest { return freeMoneyRequest("u1", "q1", "call", 10) },
			func(r *aicloud.AdmitRequest) { r.FreeMoney.PersonCounterKey.ID = "" }},
		{"free global", func() aicloud.AdmitRequest { return freeMoneyRequest("u1", "q1", "call", 10) },
			func(r *aicloud.AdmitRequest) { r.FreeMoney.GlobalCounterKey.ID = "" }},
		{"invalid digest", func() aicloud.AdmitRequest { return paidRequest("u1", "q1", "call", 10) },
			func(r *aicloud.AdmitRequest) { r.Prepared.BodySHA256 = "bad" }},
		{"free changed bound", func() aicloud.AdmitRequest { return freeMoneyRequest("u1", "q1", "call", 10) },
			func(r *aicloud.AdmitRequest) {
				r.FreeMoney.Prepared.BodySHA256 = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
			}},
		{"missing bound", func() aicloud.AdmitRequest { return paidRequest("u1", "q1", "call", 10) },
			func(r *aicloud.AdmitRequest) { r.PaidMoney = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.make()
			tc.change(&r)
			if err := snapshotPreparedRequest(&r); err == nil {
				t.Fatal("malformed guarded admission accepted")
			}
		})
	}
}
