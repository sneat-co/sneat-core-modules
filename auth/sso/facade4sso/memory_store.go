// Copyright 2026 Sneat.app

package facade4sso

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
)

// MemoryStore is useful for deterministic local development and tests. Production
// deployments use the Firestore-backed implementation.
type MemoryStore struct {
	mu         sync.Mutex
	configs    map[string]dbo4sso.Config
	domains    map[string]dbo4sso.DomainRoute
	hosts      map[string]dbo4sso.HostRoute
	flows      map[string]dbo4sso.Flow
	identities map[string]dbo4sso.ExternalIdentity
	exchanges  map[string]dbo4sso.Exchange
	audits     []dbo4sso.AuditEvent
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		configs:    map[string]dbo4sso.Config{},
		domains:    map[string]dbo4sso.DomainRoute{},
		hosts:      map[string]dbo4sso.HostRoute{},
		flows:      map[string]dbo4sso.Flow{},
		identities: map[string]dbo4sso.ExternalIdentity{},
		exchanges:  map[string]dbo4sso.Exchange{},
		audits:     []dbo4sso.AuditEvent{},
	}
}

func (s *MemoryStore) GetConfig(_ context.Context, spaceID string) (dbo4sso.Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.configs[spaceID]
	if !ok {
		return dbo4sso.Config{}, ErrNotFound
	}
	return value, nil
}

func (s *MemoryStore) SaveConfig(_ context.Context, config dbo4sso.Config) error {
	if err := config.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous, ok := s.configs[config.SpaceID]; ok {
		if config.Version != previous.Version+1 {
			return ErrInvalidFlow
		}
		for _, domain := range previous.EmailDomains {
			if route, exists := s.domains[domain]; exists && route.SpaceID == config.SpaceID {
				delete(s.domains, domain)
			}
		}
		for _, host := range previous.LoginHosts {
			if route, exists := s.hosts[host]; exists && route.SpaceID == config.SpaceID {
				delete(s.hosts, host)
			}
		}
	} else if config.Version != 1 {
		return ErrInvalidFlow
	}
	s.configs[config.SpaceID] = config
	return nil
}

func (s *MemoryStore) DeleteConfig(_ context.Context, spaceID string, expectedVersion int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	config, ok := s.configs[spaceID]
	if !ok {
		return ErrNotFound
	}
	if config.Version != expectedVersion {
		return ErrInvalidFlow
	}
	s.removeRoutes(config)
	delete(s.configs, spaceID)
	return nil
}

func (s *MemoryStore) removeRoutes(config dbo4sso.Config) {
	for _, domain := range config.EmailDomains {
		if route, exists := s.domains[domain]; exists && route.SpaceID == config.SpaceID {
			delete(s.domains, domain)
		}
	}
	for _, host := range config.LoginHosts {
		if route, exists := s.hosts[host]; exists && route.SpaceID == config.SpaceID {
			delete(s.hosts, host)
		}
	}
}

func (s *MemoryStore) GetHostRoute(_ context.Context, host string) (dbo4sso.HostRoute, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.hosts[host]
	if !ok {
		return dbo4sso.HostRoute{}, ErrNotFound
	}
	return value, nil
}

func (s *MemoryStore) GetDomainRoute(_ context.Context, domain string) (dbo4sso.DomainRoute, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.domains[domain]
	if !ok {
		return dbo4sso.DomainRoute{}, ErrNotFound
	}
	return value, nil
}

func (s *MemoryStore) PutFlow(_ context.Context, flow dbo4sso.Flow) error {
	if err := flow.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.flows[flow.StateHash]; exists {
		return fmt.Errorf("duplicate SSO flow")
	}
	s.flows[flow.StateHash] = flow
	return nil
}

func (s *MemoryStore) ConsumeFlow(_ context.Context, stateHash string) (dbo4sso.Flow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.flows[stateHash]
	if !ok {
		return dbo4sso.Flow{}, ErrInvalidFlow
	}
	delete(s.flows, stateHash)
	return value, nil
}

func (s *MemoryStore) Activate(_ context.Context, config dbo4sso.Config, route dbo4sso.DomainRoute, hostRoute *dbo4sso.HostRoute) error {
	if err := config.Validate(); err != nil {
		return err
	}
	if err := route.Validate(); err != nil {
		return err
	}
	if hostRoute != nil {
		if err := hostRoute.Validate(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.configs[config.SpaceID]
	if !ok || current.Version != config.Version {
		return ErrInvalidFlow
	}
	if claimed, exists := s.domains[route.Domain]; exists && claimed.SpaceID != route.SpaceID {
		return ErrDomainClaimed
	}
	if hostRoute != nil {
		if claimed, exists := s.hosts[hostRoute.Host]; exists && claimed.SpaceID != hostRoute.SpaceID {
			return ErrDomainClaimed
		}
	}
	s.configs[config.SpaceID] = config
	s.domains[route.Domain] = route
	if hostRoute != nil {
		s.hosts[hostRoute.Host] = *hostRoute
	}
	return nil
}

func (s *MemoryStore) GetExternalIdentity(_ context.Context, key string) (dbo4sso.ExternalIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.identities[key]
	if !ok {
		return dbo4sso.ExternalIdentity{}, ErrNotFound
	}
	return value, nil
}

func (s *MemoryStore) LinkExternalIdentity(_ context.Context, identity dbo4sso.ExternalIdentity) error {
	if err := identity.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, exists := s.identities[identity.Key]; exists {
		if current.UserID != identity.UserID {
			return ErrIdentityClaimed
		}
		for _, spaceID := range identity.SpaceIDs {
			if !slices.Contains(current.SpaceIDs, spaceID) {
				current.SpaceIDs = append(current.SpaceIDs, spaceID)
			}
		}
		identity = current
	}
	s.identities[identity.Key] = identity
	return nil
}

func (s *MemoryStore) PutExchange(_ context.Context, exchange dbo4sso.Exchange) error {
	if err := exchange.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exchanges[exchange.CodeHash] = exchange
	return nil
}

func (s *MemoryStore) ConsumeExchange(_ context.Context, codeHash string) (dbo4sso.Exchange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.exchanges[codeHash]
	if !ok {
		return dbo4sso.Exchange{}, ErrInvalidFlow
	}
	delete(s.exchanges, codeHash)
	return value, nil
}

func (s *MemoryStore) AppendAudit(_ context.Context, event dbo4sso.AuditEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audits = append(s.audits, event)
	return nil
}

func (s *MemoryStore) AuditEvents() []dbo4sso.AuditEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]dbo4sso.AuditEvent(nil), s.audits...)
}
