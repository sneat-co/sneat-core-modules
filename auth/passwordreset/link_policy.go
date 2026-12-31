// Copyright 2026 Sneat.app

package passwordreset

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
)

// LinkLimit is a budget in a fixed window. The zero value refuses everything.
type LinkLimit struct {
	Max    int
	Window time.Duration
}

// LinkPolicy limits the sign-in links of one product apart from every other
// product and from password resets, so that a flood stops only these links.
type LinkPolicy struct {
	// ClientIP returns the visitor's address, or "" if it is not proven. Then
	// no link is sent, because its network could not be limited.
	ClientIP func(*http.Request) string
	// DB keeps the counters beside those of DALLimiter, with the same fields.
	DB dal.DB
	// Requests counts every request of a network. The others count only a
	// request that may send an email.
	Requests, Network, Product, Email LinkLimit
}

// sendLink answers honestly, because a link goes to every address, with or
// without an account: 429 for a used-up network and 503 if no email was sent.
// Only a used-up email address and a disabled account get the usual 202.
func (s *Service) sendLink(w http.ResponseWriter, r *http.Request, product Product, flow actionFlow, email, continueURL string) {
	status, err := product.Links.admit(r, product.Origin, email)
	if status == 0 && err == nil {
		if err := s.deliver(r, product, flow, email, continueURL); err == nil || strings.Contains(err.Error(), "USER_DISABLED") {
			status = http.StatusAccepted
		}
	} else {
		s.observe(r.Context(), refusalOutcome(err))
	}
	switch status {
	case http.StatusAccepted:
		writeAccepted(w)
	case http.StatusTooManyRequests:
		w.WriteHeader(status)
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

// admit counts the request and returns the status that refuses it, or 0.
func (p *LinkPolicy) admit(r *http.Request, product, email string) (refusal int, err error) {
	network := networkOf(p.ClientIP(r))
	if network == "" {
		return 0, errUnprovenAddress
	}
	ctx, cancel := context.WithTimeout(r.Context(), linkCountTimeout)
	defer cancel()
	counters := []struct {
		id      string
		limit   LinkLimit
		refusal int
	}{
		{"requests " + network, p.Requests, http.StatusTooManyRequests},
		{"network " + network, p.Network, http.StatusTooManyRequests},
		{"product", p.Product, http.StatusServiceUnavailable},
		{emailKey(email), p.Email, http.StatusAccepted},
	}
	newRecord := func(i int) record.Record {
		return newLimiterRecord(hashLimiterKey("links " + product + " " + counters[i].id))
	}
	count := func(i int, rec record.Record) limiterCounter {
		return currentWindow(*rec.Data().(*limiterCounter), linkClock(), counters[i].limit.Window)
	}
	// An endless repeat ends here, with one read and without any lock.
	requests := newRecord(0)
	if err = p.DB.Get(ctx, requests); err != nil && !record.IsNotFound(err) {
		return 0, err
	}
	if count(0, requests).Count >= p.Requests.Max {
		return http.StatusTooManyRequests, nil
	}
	// Firestore keeps the shared counters right, but 20 people at once make it
	// refuse most of them after half a minute. One at a time takes milliseconds.
	select {
	case linkQueue <- struct{}{}:
		defer func() { <-linkQueue }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	err = p.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		refusal = 0
		records := make([]record.Record, len(counters))
		for i := range counters {
			records[i] = newRecord(i)
		}
		if err := tx.GetMulti(ctx, records); err != nil {
			return err
		}
		for i, c := range counters {
			if err := records[i].Error(); err != nil {
				return err
			}
			counter := count(i, records[i])
			if counter.Count >= c.limit.Max {
				refusal = c.refusal
				records = records[:min(1, i)] // Only the request itself counts.
				break
			}
			counter.Count++
			counter.ExpiresAt = linkClock().Add(2 * c.limit.Window)
			setCounterData(records[i], counter)
		}
		for _, rec := range records {
			if err := tx.Set(ctx, rec); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return refusal, nil
}

var (
	linkClock          = time.Now
	linkCountTimeout   = 10 * time.Second
	linkQueue          = make(chan struct{}, 1)
	errUnprovenAddress = errors.New("passwordreset: the address of the visitor is not proven")
)

// networkOf is one IPv4 address or an IPv6 /56, which one household may hold.
func networkOf(address string) string {
	ip := net.ParseIP(address)
	if ip == nil {
		return ""
	}
	if ip.To4() != nil {
		return ip.String()
	}
	return ip.Mask(net.CIDRMask(56, 128)).String() + "/56"
}
