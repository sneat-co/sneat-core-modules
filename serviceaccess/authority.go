// Copyright 2026 Sneat.app

// Package serviceaccess defines the host-bound authority for a paid Space service.
// It contains no provider, product, storage or extension implementation.
package serviceaccess

import (
	"context"
	"time"
)

type Mode string

const (
	ModeTest Mode = "test"
	ModeLive Mode = "live"
)

// Scope is selected by the server. A storefront or sign-in request cannot select
// its payment mode or substitute another product's service entitlement.
type Scope struct {
	SpaceID   string
	Mode      Mode
	ServiceID string
}

type Status string

const (
	StatusPaid   Status = "paid"
	StatusUnpaid Status = "unpaid"
)

// Evidence is a current, reconciled service fact. Revision must be positive even
// for known unpaid service; a missing migration mapping is not an unpaid fact.
// PaidFrom is inclusive and PaidThrough is exclusive. Scheduled cancellation is
// informational: the authority supplies the actual paid interval independently.
type Evidence struct {
	Scope        Scope
	Revision     int64
	Status       Status
	PaidFrom     time.Time
	PaidThrough  time.Time
	ScheduledEnd time.Time
}

// Authority must resolve current server-owned financial evidence on every call.
// It must not synthesize paid service from provider subscription status, client
// metadata, or an unmigrated SSO configuration. Missing/unknown facts are errors.
type Authority interface {
	ReadServiceAccess(context.Context, Scope) (Evidence, error)
}
