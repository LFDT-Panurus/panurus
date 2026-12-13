/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package auditdb

import (
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker"
)

type (
	// Locker coordinates exclusive access to enrollment IDs during auditor processing.
	Locker = locker.Locker
	// lockerConfig is the top-level configuration for the auditor EID locker.
	lockerConfig = locker.Config
)

var (
	ErrLockContention      = locker.ErrLockContention
	ErrLockAcquireTimeout  = locker.ErrLockAcquireTimeout
	ErrLockLost            = locker.ErrLockLost
	ErrLockNotHeld         = locker.ErrLockNotHeld
	ErrLockSetWidened      = locker.ErrLockSetWidened
	ErrLockerOwnerRequired = locker.ErrLockerOwnerRequired
)

// defaultLockerConfig returns the default auditor locker configuration.
func defaultLockerConfig() lockerConfig {
	return locker.DefaultConfig()
}
