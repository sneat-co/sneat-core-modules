// Copyright 2026 Sneat.app

package dal4sso

import (
	"context"
	"errors"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

type Store struct {
	db dal.DB
}

func NewStore(db dal.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("SSO store requires a DALgo database")
	}
	return &Store{db: db}, nil
}

func configKey(spaceID string) *record.Key {
	return coretypes.NewSpaceModuleKey(coretypes.SpaceID(spaceID), coretypes.ExtID(const4sso.ExtensionID))
}

// Global SSO claims and one-use coordination belong to ext/sso. Tenant
// configuration continues to use spaces/{space}/ext/sso through configKey.
func infrastructureKey(collection, id string) *record.Key {
	return record.NewKeyWithParentAndID(record.NewKeyWithID("ext", const4sso.ExtensionID), collection, id)
}

func domainKey(domain string) *record.Key {
	return infrastructureKey(const4sso.DomainCollection, domain)
}

func hostKey(host string) *record.Key {
	return infrastructureKey(const4sso.HostCollection, host)
}

func flowKey(stateHash string) *record.Key {
	return infrastructureKey(const4sso.FlowCollection, stateHash)
}

func identityKey(key string) *record.Key {
	return infrastructureKey(const4sso.IdentityCollection, key)
}

func exchangeKey(codeHash string) *record.Key {
	return infrastructureKey(const4sso.ExchangeCollection, codeHash)
}

func auditKey(id string) *record.Key {
	return infrastructureKey(const4sso.AuditCollection, id)
}

func (s *Store) GetConfig(ctx context.Context, spaceID string) (dbo4sso.Config, error) {
	return get[dbo4sso.Config](ctx, s.db, configKey(spaceID))
}

func (s *Store) SaveConfig(ctx context.Context, config dbo4sso.Config) error {
	if err := config.Validate(); err != nil {
		return err
	}
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		previous, previousFound, err := getOptional[dbo4sso.Config](ctx, tx, configKey(config.SpaceID))
		if err != nil {
			return err
		}
		if previousFound && config.Version != previous.Version+1 || !previousFound && config.Version != 1 {
			return facade4sso.ErrInvalidFlow
		}
		type routeRead struct {
			key   *record.Key
			route dbo4sso.DomainRoute
			found bool
		}
		routes := make([]routeRead, 0, len(previous.EmailDomains))
		hostRoutes := make([]struct {
			key   *record.Key
			route dbo4sso.HostRoute
			found bool
		}, 0, len(previous.LoginHosts))
		if previousFound {
			for _, domain := range previous.EmailDomains {
				route, found, getErr := getOptional[dbo4sso.DomainRoute](ctx, tx, domainKey(domain))
				if getErr != nil {
					return getErr
				}
				routes = append(routes, routeRead{key: domainKey(domain), route: route, found: found})
			}
			for _, host := range previous.LoginHosts {
				route, found, getErr := getOptional[dbo4sso.HostRoute](ctx, tx, hostKey(host))
				if getErr != nil {
					return getErr
				}
				hostRoutes = append(hostRoutes, struct {
					key   *record.Key
					route dbo4sso.HostRoute
					found bool
				}{key: hostKey(host), route: route, found: found})
			}
		}
		for _, route := range routes {
			if route.found && route.route.SpaceID == config.SpaceID {
				if err = tx.Delete(ctx, route.key); err != nil {
					return err
				}
			}
		}
		for _, route := range hostRoutes {
			if route.found && route.route.SpaceID == config.SpaceID {
				if err = tx.Delete(ctx, route.key); err != nil {
					return err
				}
			}
		}
		return tx.Set(ctx, newRecord(configKey(config.SpaceID), &config))
	})
}

func (s *Store) DeleteConfig(ctx context.Context, spaceID string, expectedVersion int) error {
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		config, err := get[dbo4sso.Config](ctx, tx, configKey(spaceID))
		if err != nil {
			return err
		}
		if config.Version != expectedVersion {
			return facade4sso.ErrInvalidFlow
		}
		var domainsToDelete []*record.Key
		for _, domain := range config.EmailDomains {
			route, found, getErr := getOptional[dbo4sso.DomainRoute](ctx, tx, domainKey(domain))
			if getErr != nil {
				return getErr
			}
			if found && route.SpaceID == spaceID {
				domainsToDelete = append(domainsToDelete, domainKey(domain))
			}
		}
		var hostsToDelete []*record.Key
		for _, host := range config.LoginHosts {
			route, found, getErr := getOptional[dbo4sso.HostRoute](ctx, tx, hostKey(host))
			if getErr != nil {
				return getErr
			}
			if found && route.SpaceID == spaceID {
				hostsToDelete = append(hostsToDelete, hostKey(host))
			}
		}
		for _, k := range domainsToDelete {
			if err = tx.Delete(ctx, k); err != nil {
				return err
			}
		}
		for _, k := range hostsToDelete {
			if err = tx.Delete(ctx, k); err != nil {
				return err
			}
		}
		return tx.Delete(ctx, configKey(spaceID))
	})
}

func (s *Store) GetDomainRoute(ctx context.Context, domain string) (dbo4sso.DomainRoute, error) {
	return get[dbo4sso.DomainRoute](ctx, s.db, domainKey(domain))
}

func (s *Store) GetHostRoute(ctx context.Context, host string) (dbo4sso.HostRoute, error) {
	return get[dbo4sso.HostRoute](ctx, s.db, hostKey(host))
}

func (s *Store) PutFlow(ctx context.Context, flow dbo4sso.Flow) error {
	if err := flow.Validate(); err != nil {
		return err
	}
	return insertUnique(ctx, s.db, flowKey(flow.StateHash), &flow)
}

func (s *Store) ConsumeFlow(ctx context.Context, stateHash string) (dbo4sso.Flow, error) {
	var value dbo4sso.Flow
	err := s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		loaded, err := get[dbo4sso.Flow](ctx, tx, flowKey(stateHash))
		if err != nil {
			return err
		}
		value = loaded
		return tx.Delete(ctx, flowKey(stateHash))
	})
	if errors.Is(err, facade4sso.ErrNotFound) {
		err = facade4sso.ErrInvalidFlow
	}
	return value, err
}

func (s *Store) Activate(ctx context.Context, config dbo4sso.Config, route dbo4sso.DomainRoute, hostRoute *dbo4sso.HostRoute) error {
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
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		current, err := get[dbo4sso.Config](ctx, tx, configKey(config.SpaceID))
		if err != nil || current.Version != config.Version {
			return facade4sso.ErrInvalidFlow
		}
		claimed, found, err := getOptional[dbo4sso.DomainRoute](ctx, tx, domainKey(route.Domain))
		if err != nil {
			return err
		}
		if found && claimed.SpaceID != route.SpaceID {
			return facade4sso.ErrDomainClaimed
		}
		var claimedHost dbo4sso.HostRoute
		var hostFound bool
		if hostRoute != nil {
			claimedHost, hostFound, err = getOptional[dbo4sso.HostRoute](ctx, tx, hostKey(hostRoute.Host))
			if err != nil {
				return err
			}
			if hostFound && claimedHost.SpaceID != hostRoute.SpaceID {
				return facade4sso.ErrDomainClaimed
			}
		}
		if err = tx.Set(ctx, newRecord(configKey(config.SpaceID), &config)); err != nil {
			return err
		}
		if err = tx.Set(ctx, newRecord(domainKey(route.Domain), &route)); err != nil {
			return err
		}
		if hostRoute != nil {
			return tx.Set(ctx, newRecord(hostKey(hostRoute.Host), hostRoute))
		}
		return nil
	})
}

func (s *Store) GetExternalIdentity(ctx context.Context, key string) (dbo4sso.ExternalIdentity, error) {
	return get[dbo4sso.ExternalIdentity](ctx, s.db, identityKey(key))
}

func (s *Store) LinkExternalIdentity(ctx context.Context, identity dbo4sso.ExternalIdentity) error {
	if err := identity.Validate(); err != nil {
		return err
	}
	if err := accountguard.CheckRequiredUID(identity.UserID); err != nil {
		return err
	}
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := accountguard.CheckRequiredUID(identity.UserID); err != nil {
			return err
		}
		current, found, err := getOptional[dbo4sso.ExternalIdentity](ctx, tx, identityKey(identity.Key))
		if err != nil {
			return err
		}
		if found {
			if err := accountguard.CheckRequiredUID(current.UserID); err != nil {
				return err
			}
			if current.UserID != identity.UserID {
				return facade4sso.ErrIdentityClaimed
			}
			for _, spaceID := range identity.SpaceIDs {
				if !contains(current.SpaceIDs, spaceID) {
					current.SpaceIDs = append(current.SpaceIDs, spaceID)
				}
			}
			identity = current
		}
		return tx.Set(ctx, newRecord(identityKey(identity.Key), &identity))
	})
}

func (s *Store) PutExchange(ctx context.Context, exchange dbo4sso.Exchange) error {
	if err := exchange.Validate(); err != nil {
		return err
	}
	return insertUnique(ctx, s.db, exchangeKey(exchange.CodeHash), &exchange)
}

func (s *Store) ConsumeExchange(ctx context.Context, codeHash string) (dbo4sso.Exchange, error) {
	var value dbo4sso.Exchange
	err := s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		loaded, err := get[dbo4sso.Exchange](ctx, tx, exchangeKey(codeHash))
		if err != nil {
			return err
		}
		if err := accountguard.CheckRequiredUID(loaded.UserID); err != nil {
			return err
		}
		value = loaded
		return tx.Delete(ctx, exchangeKey(codeHash))
	})
	if errors.Is(err, facade4sso.ErrNotFound) {
		err = facade4sso.ErrInvalidFlow
	}
	return value, err
}

func (s *Store) AppendAudit(ctx context.Context, event dbo4sso.AuditEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	return insertUnique(ctx, s.db, auditKey(event.ID), &event)
}

func get[T any](ctx context.Context, getter dal.Getter, key *record.Key) (T, error) {
	var value T
	rec := record.NewRecordWithData(key, &value)
	if err := getter.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return value, facade4sso.ErrNotFound
		}
		return value, err
	}
	return value, nil
}

func getOptional[T any](ctx context.Context, getter dal.Getter, key *record.Key) (T, bool, error) {
	value, err := get[T](ctx, getter, key)
	if errors.Is(err, facade4sso.ErrNotFound) {
		return value, false, nil
	}
	return value, err == nil, err
}

func newRecord(key *record.Key, data any) record.Record {
	rec := record.NewRecordWithData(key, data)
	rec.SetError(nil)
	return rec
}

func insertUnique(ctx context.Context, db dal.DB, key *record.Key, data any) error {
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		exists, err := tx.Exists(ctx, key)
		if err != nil {
			return err
		}
		if exists {
			return errors.New("SSO single-use record already exists")
		}
		return tx.Insert(ctx, newRecord(key, data))
	})
}

func contains(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}
