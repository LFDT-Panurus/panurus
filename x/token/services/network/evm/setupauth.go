/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

import (
	"context"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/endorsement"
)

// authorizeSetupWithLocalIssuer is the evmDriver's setupAuthorizer. It signs with the first issuer of the
// TMS's current public parameters for which this node holds a key.
func (d *evmDriver) authorizeSetupWithLocalIssuer(ctx view.Context, tmsID token2.TMSID, msg []byte) (*endorsement.SetupAuthorization, error) {
	tms, err := d.resolveTMS(tmsID)
	if err != nil {
		return nil, errors.Wrapf(err, "no tms found for [%s]", tmsID)
	}
	if tms == nil {
		return nil, errors.Errorf("no tms found for [%s]", tmsID)
	}
	currentPP := tms.PublicParameters()
	if currentPP == nil || currentPP.PublicParameters == nil {
		return nil, errors.Errorf("no current public parameters found for [%s]", tmsID)
	}

	return signSetupAuthorization(ctx.Context(), currentPP.Issuers(), func(c context.Context, id token2.Identity) (token2.Signer, error) {
		wallet, err := tms.WalletManager().IssuerWallet(c, id)
		if err != nil {
			return nil, err
		}

		return wallet.GetSigner(c, id)
	}, msg)
}

// signSetupAuthorization signs msg with the first of issuers that signerFor can produce a key for. It
// fails if there is none, because an update nobody authorized would only be refused by the endorsers.
func signSetupAuthorization(
	ctx context.Context,
	issuers []token2.Identity,
	signerFor func(context.Context, token2.Identity) (token2.Signer, error),
	msg []byte,
) (*endorsement.SetupAuthorization, error) {
	if len(issuers) == 0 {
		return nil, errors.New("the current public parameters declare no issuers")
	}
	var lastErr error
	for _, id := range issuers {
		signer, err := signerFor(ctx, id)
		if err != nil {
			lastErr = err

			continue
		}
		sig, err := signer.Sign(msg)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to sign with issuer [%s]", id)
		}

		return &endorsement.SetupAuthorization{Signer: id, Signature: sig}, nil
	}

	return nil, errors.Wrap(lastErr, "this node holds no key of any current issuer")
}
