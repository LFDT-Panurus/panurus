/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import "github.com/LFDT-Panurus/panurus/token/driver"

// NewIssueAction builds an IssueAction for the external token_test package.
func NewIssueAction(a driver.IssueAction) *IssueAction {
	return &IssueAction{a: a}
}
