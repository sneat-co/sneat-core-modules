// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"reflect"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/aicloud"
)

// NewAuthorizedQuestionStore requires current authority for every admission and
// replay. The clock must be a trusted runtime clock, never a request timestamp.
// NewQuestionStore retains the legacy behavior for callers that do not opt in.
func NewAuthorizedQuestionStore(contended func(error) bool, authority aicloud.AdmissionAuthority, now func() time.Time) (*QuestionStore, error) {
	if nilAdmissionAuthority(authority) || now == nil {
		return nil, aicloud.ErrAdmissionAuthority
	}
	s := NewQuestionStore(contended)
	s.authorityRequired, s.authority, s.authorityNow = true, authority, now
	return s, nil
}

func nilAdmissionAuthority(authority aicloud.AdmissionAuthority) bool {
	if authority == nil {
		return true
	}
	v := reflect.ValueOf(authority)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

// RequiresAdmissionAuthority implements the optional hard-admission marker.
func (s *QuestionStore) RequiresAdmissionAuthority() bool {
	return s != nil && s.authorityRequired
}

// Embedding only this interface hides the underlying read-write transaction.
type admissionReadTransaction struct{ dal.ReadTransaction }

func (s *QuestionStore) validateAuthorityRequest(req aicloud.AdmitRequest) error {
	if !s.authorityRequired {
		return nil
	}
	if nilAdmissionAuthority(s.authority) || s.authorityNow == nil {
		return aicloud.ErrAdmissionAuthority
	}
	for _, identity := range []string{req.Product, req.UserID, req.AccountID, req.CallID, req.Key, req.AuthorityScopeID} {
		if !aicloud.ValidAdmissionIdentity(identity) {
			return aicloud.ErrAdmissionAuthority
		}
	}
	if req.Kind != aicloud.CallChat && req.Kind != aicloud.CallDecision {
		return aicloud.ErrAdmissionAuthority
	}
	return nil
}

func (s *QuestionStore) authorizeAdmission(ctx context.Context, tx dal.ReadwriteTransaction, req aicloud.AdmitRequest) error {
	if !s.authorityRequired {
		return nil
	}
	observedAt := s.authorityNow().UTC()
	if observedAt.IsZero() {
		return aicloud.ErrAdmissionAuthority
	}
	input := aicloud.AdmissionAuthorityInput{
		Product: req.Product, UserID: req.UserID, AccountID: req.AccountID, CallID: req.CallID,
		QuestionKey: req.Key, ScopeID: req.AuthorityScopeID, Kind: req.Kind, ObservedAt: observedAt,
	}
	if err := s.authority.AuthorizeAIAdmission(ctx, admissionReadTransaction{tx}, input); err != nil {
		// Do not propagate a callback's private scope, provider error, or payload into logs.
		return aicloud.ErrAdmissionAuthority
	}
	return nil
}
