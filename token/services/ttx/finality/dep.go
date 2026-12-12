/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package finality

import (
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
)

// TokenManagementServiceProvider returns the token management service of a TMS.
// NewTokenRequestHasher and NewSelectorManagerProvider take one.
type TokenManagementServiceProvider = dep.TokenManagementServiceProvider

// Network is the network service NewListener reads transaction envelopes from.
type Network = dep.Network
