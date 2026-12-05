/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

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
