/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric

import (
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/lookup"
)

// NewCommittedSetupListenerForTest builds the listener connect wraps the setup listener with.
func NewCommittedSetupListenerForTest(inner lookup.Listener, ledger driver.Ledger, namespace, hashKey string, attempts int, delay time.Duration) (lookup.Listener, func()) {
	l := newCommittedSetupListener(inner, ledger, namespace, hashKey)
	l.attempts, l.delay = attempts, delay

	return l, l.wg.Wait
}
