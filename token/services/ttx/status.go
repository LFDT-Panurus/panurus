/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
)

// TxStatus is the status of a transaction
type TxStatus = dbdriver.TxStatus

const (
	// Unknown is the status of a transaction that is unknown
	Unknown TxStatus = dbdriver.Unknown
	// Pending is the status of a transaction that has been submitted to the ledger
	Pending TxStatus = dbdriver.Pending
	// Confirmed is the status of a transaction that has been confirmed by the ledger
	Confirmed TxStatus = dbdriver.Confirmed
	// Deleted is the status of a transaction that has been deleted due to a failure to commit
	Deleted TxStatus = dbdriver.Deleted
	// Orphan is the status of a transaction that never reached the ledger
	Orphan TxStatus = dbdriver.Orphan
)

// TxStatusMessage maps TxStatus to string
var TxStatusMessage = dbdriver.TxStatusMessage
