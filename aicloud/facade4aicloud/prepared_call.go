// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"errors"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
)

// snapshotPreparedRequest removes caller/guard-owned pointers before the
// transaction can retry. All prepared and bound metadata consists of values;
// none of their later mutations can change the recorded admission intent.
func snapshotPreparedRequest(req *aicloud.AdmitRequest) error {
	if req.Prepared != nil {
		copy := *req.Prepared
		req.Prepared = &copy
	}
	if req.PaidMoney != nil {
		copy := *req.PaidMoney
		req.PaidMoney = &copy
	}
	if req.FreeMoney != nil {
		copy := *req.FreeMoney
		req.FreeMoney = &copy
	}
	if req.Prepared != nil && req.Free != nil {
		copy := *req.Free
		req.Free = &copy
	}
	if req.Prepared == nil {
		if req.RequireMoney && req.Kind == aicloud.CallChat {
			return errors.New("aicloud: guarded chat has no prepared identity")
		}
		return nil // legacy/decision calls have no prepared chat body
	}
	var err error
	if req.CountKey, err = cloneAdmissionKey(req.CountKey); err != nil {
		return err
	}
	for i, key := range req.MoneyCounterKeys {
		if i == 0 {
			req.MoneyCounterKeys = append([]*record.Key(nil), req.MoneyCounterKeys...)
		}
		if req.MoneyCounterKeys[i], err = cloneAdmissionKey(key); err != nil {
			return err
		}
	}
	if req.PaidMoney != nil {
		if req.PaidMoney.FenceKey, err = cloneAdmissionKey(req.PaidMoney.FenceKey); err != nil {
			return err
		}
		if req.PaidMoney.CounterKey, err = cloneAdmissionKey(req.PaidMoney.CounterKey); err != nil {
			return err
		}
	}
	if req.FreeMoney != nil {
		for _, target := range []**record.Key{&req.FreeMoney.SettingsKey, &req.FreeMoney.PersonCounterKey, &req.FreeMoney.GlobalCounterKey} {
			if *target, err = cloneAdmissionKey(*target); err != nil {
				return err
			}
		}
	}
	if !req.RequireMoney || req.Kind != aicloud.CallChat || req.CallID == "" {
		return errors.New("aicloud: prepared identity needs a stable guarded chat call")
	}
	if err := req.Prepared.Validate(); err != nil {
		return err
	}
	if req.PaidMoney != nil {
		if req.PaidMoney.ModelID != req.Prepared.ModelID || req.PaidMoney.Prepared != *req.Prepared {
			return aicloud.ErrPaidBasisUnresolved
		}
	} else if req.FreeMoney != nil {
		if req.FreeMoney.ModelID != req.Prepared.ModelID || req.FreeMoney.Prepared != *req.Prepared {
			return aicloud.ErrFreeMoneyUnresolved
		}
	} else {
		return errors.New("aicloud: guarded chat has no money bound")
	}
	return nil
}

func cloneAdmissionKey(key *record.Key) (*record.Key, error) {
	if key == nil {
		return nil, nil
	}
	path, err := counterPath(key)
	if err != nil {
		return nil, err
	}
	return keyFromPath(path), nil
}

func preparedIntent(ref *aicloud.PreparedCallRef) *dbo4aicloud.PreparedCallIntent {
	if ref == nil {
		return nil
	}
	return &dbo4aicloud.PreparedCallIntent{
		Version: ref.Version, ProviderID: ref.ProviderID, ModelID: ref.ModelID,
		Protocol: ref.Protocol, BodySHA256: ref.BodySHA256,
		OutputTokenField: ref.OutputTokenField, MaxOutputTokens: ref.MaxOutputTokens,
		WireRevision: ref.WireRevision,
	}
}
