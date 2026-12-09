/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"context"
	"database/sql"

	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections/iterators"
	fscsql "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common"
)

// newCancelIterator returns an iterator over rows that decodes each row with scan. Its Close
// closes rows and then calls cancel, so the query timeout covers reading the rows.
func newCancelIterator[V any](rows *sql.Rows, scan func(*V) error, cancel context.CancelFunc) iterators.Iterator[*V] {
	return fscsql.NewWrappedIteratorWithCancel(rows, scan, nil, cancel)
}

type Closer interface {
	Close() error
}

func Close(closer Closer) {
	if closer == nil {
		return
	}
	if err := closer.Close(); err != nil {
		logger.Errorf("failed closing connection: %s", err)
	}
}

func CloseFunc(closer func() error) {
	if closer == nil {
		return
	}
	if err := closer(); err != nil {
		logger.Errorf("failed closing connection: %s", err)
	}
}

// stopNotifier closes notifier when it holds a resource, such as the dedicated LISTEN connection of
// a Postgres notifier. The SQLite stores have no notifier, so it does nothing for them.
func stopNotifier(notifier any) error {
	if c, ok := notifier.(Closer); ok {
		return c.Close()
	}

	return nil
}
