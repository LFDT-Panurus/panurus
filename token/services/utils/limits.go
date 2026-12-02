/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package utils

import "github.com/LFDT-Panurus/panurus/token/token"

// The resource limits live in token/token so that the token API does not depend on this
// package. These aliases keep the existing import path working.

// ResourceLimits is an alias of token.ResourceLimits.
type ResourceLimits = token.ResourceLimits

// ResourceLimitsProvider is an alias of token.ResourceLimitsProvider.
type ResourceLimitsProvider = token.ResourceLimitsProvider

// StaticResourceLimits is an alias of token.StaticResourceLimits.
type StaticResourceLimits = token.StaticResourceLimits

// DefaultResourceLimits returns the resource limits enforced when no override is configured.
func DefaultResourceLimits() ResourceLimits { return token.DefaultResourceLimits() }
