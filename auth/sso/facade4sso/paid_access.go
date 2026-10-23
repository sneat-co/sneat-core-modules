// Copyright 2026 Sneat.app

package facade4sso

import (
	"context"
	"errors"
	"reflect"

	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/serviceaccess"
)

type PaidAccessEnforcement uint8

const (
	// PaidAccessLegacyUnarmed is the zero value for existing hosts. It preserves
	// their configuration until consent, migration and recovery have been proved.
	PaidAccessLegacyUnarmed PaidAccessEnforcement = iota
	PaidAccessRequired
)

type PaidAccessOptions struct {
	Enforcement PaidAccessEnforcement
	Authority   serviceaccess.Authority
	Mode        serviceaccess.Mode
}

var (
	ErrPaymentRequired   = errors.New("paid Space SSO access required")
	ErrAccessUnavailable = errors.New("space SSO paid access is unavailable")
)

func (p PaidAccessOptions) validate() error {
	switch p.Enforcement {
	case PaidAccessLegacyUnarmed:
		if p.Authority != nil || p.Mode != "" {
			return errors.New("unarmed SSO paid access must not bind an authority or mode")
		}
	case PaidAccessRequired:
		if nilAuthority(p.Authority) || p.Mode != serviceaccess.ModeTest && p.Mode != serviceaccess.ModeLive {
			return errors.New("required SSO paid access needs an authority and a valid host payment mode")
		}
	default:
		return errors.New("unknown SSO paid access enforcement mode")
	}
	return nil
}

func nilAuthority(authority serviceaccess.Authority) bool {
	if authority == nil {
		return true
	}
	value := reflect.ValueOf(authority)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func (s *Service) requirePaidAccess(ctx context.Context, spaceID string) error {
	if s.options.PaidAccess.Enforcement == PaidAccessLegacyUnarmed {
		return nil
	}
	scope := serviceaccess.Scope{SpaceID: spaceID, Mode: s.options.PaidAccess.Mode, ServiceID: const4sso.ExtensionID}
	evidence, err := s.options.PaidAccess.Authority.ReadServiceAccess(ctx, scope)
	if err != nil || evidence.Scope != scope || evidence.Revision <= 0 {
		return ErrAccessUnavailable
	}
	switch evidence.Status {
	case serviceaccess.StatusUnpaid:
		return ErrPaymentRequired
	case serviceaccess.StatusPaid:
		if evidence.PaidFrom.IsZero() || !evidence.PaidThrough.After(evidence.PaidFrom) {
			return ErrAccessUnavailable
		}
		now := s.options.Now()
		if now.Before(evidence.PaidFrom) || !now.Before(evidence.PaidThrough) {
			return ErrPaymentRequired
		}
		return nil
	default:
		return ErrAccessUnavailable
	}
}

// Re-read configuration as well as service access at authentication boundaries.
// Administrative configuration methods deliberately do not call this guard.
func (s *Service) requireCurrentAccess(ctx context.Context, expected dbo4sso.Config) error {
	current, err := s.options.Store.GetConfig(ctx, expected.SpaceID)
	if err != nil || current.Version != expected.Version || current.Status != expected.Status ||
		current.Protocol != expected.Protocol || configProviderID(current) != configProviderID(expected) {
		return ErrInvalidFlow
	}
	return s.requirePaidAccess(ctx, current.SpaceID)
}
