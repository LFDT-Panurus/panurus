/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package boolpolicy

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// RequestRecipientIdentity requests a policy identity from the given parties.
// The policy expression (e.g. "$0 OR $1") governs how component signatures are evaluated.
func RequestRecipientIdentity(vctx view.Context, policy string, parties []token.Identity, opts ...token.ServiceOption) (token.Identity, error) {
	if len(parties) == 0 {
		return nil, errors.New("policy recipient identity requires at least 1 party")
	}
	if policy == "" {
		return nil, errors.New("policy expression cannot be empty")
	}
	ast, err := boolpolicy.Parse(policy)
	if err != nil {
		return nil, errors.Wrapf(err, "invalid policy expression [%s]", policy)
	}
	ctx := context.Background()
	if vctx != nil {
		ctx = vctx.Context()
	}
	if maxComponents := idriver.MaxIdentityComponentsFrom(ctx); len(parties) > maxComponents {
		return nil, errors.Errorf("policy recipient identity exceeds max component count [%d] (max [%d])", len(parties), maxComponents)
	}
	if err := validatePolicyRefs(ast, len(parties)); err != nil {
		return nil, err
	}

	return ttx.RequestPolicyIdentity(vctx, policy, ttx.ToViewIdentities(parties), opts...)
}
