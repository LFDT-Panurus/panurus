/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package db

import (
	"sync"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/lazy"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
)

var logger = logging.MustGetLogger()

type ConfigService interface {
	ConfigurationFor(network string, channel string, namespace string) (driver.Configuration, error)
}

type StoreServiceManager[S any] interface {
	StoreServiceByTMSId(token.TMSID) (S, error)
}

type manager[S any] struct {
	lazy.Provider[token.TMSID, S]

	// mu guards stoppers and stopped.
	mu sync.Mutex
	// stoppers are the stores built so far that run background work, such as the notifier
	// listener of a Postgres store.
	stoppers []interface{ Stop() error }
	stopped  bool
}

// Stop ends the background work of the stores this manager built. It does not close their connection
// pools, which the persistence layer owns. It is idempotent and returns the joined errors.
func (m *manager[S]) Stop() error {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()

		return nil
	}
	m.stopped = true
	stoppers := m.stoppers
	m.mu.Unlock()

	var errs []error
	for _, s := range stoppers {
		errs = append(errs, s.Stop())
	}

	return errors.Join(errs...)
}

func NewStoreServiceManager[S any, T any](
	config ConfigService,
	prefix string,
	constructor func(name driver2.PersistenceName, params ...string) (S, error),
	mapper func(S) (T, error),
) StoreServiceManager[T] {
	m := &manager[T]{}
	m.Provider = lazy.NewProviderWithKeyMapper(services.Key, func(tmsID token.TMSID) (T, error) {
		logger.Infof("Creating manager for %T for [%s] and prefix [%s]", new(T), tmsID, prefix)
		cfg, err := config.ConfigurationFor(tmsID.Network, tmsID.Channel, tmsID.Namespace)
		if err != nil {
			return utils.Zero[T](), err
		}

		persistenceName, err := common.GetPersistenceName(cfg, prefix)
		if err != nil {
			return utils.Zero[T](), err
		}

		s, err := constructor(
			persistenceName,
			tmsID.Network,
			tmsID.Channel,
			tmsID.Namespace,
		)
		if err != nil {
			return utils.Zero[T](), err
		}
		if st, ok := any(s).(interface{ Stop() error }); ok {
			m.mu.Lock()
			m.stoppers = append(m.stoppers, st)
			m.mu.Unlock()
		}

		return mapper(s)
	})

	return m
}

func (m *manager[S]) StoreServiceByTMSId(id token.TMSID) (S, error) { return m.Get(id) }
