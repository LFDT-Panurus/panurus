/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

import (
	"context"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/abi"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/keys"
)

// TokenState read methods the driver calls. The signatures are canonical ABI forms; their selectors
// are what the contract dispatches on.
const (
	getTokenMethod            = "getToken(bytes32)"         // #nosec G101 -- ABI method signature
	areTokensSpentMethod      = "areTokensSpent(bytes32[])" // #nosec G101 -- ABI method signature
	getPublicParametersMethod = "getPublicParameters()"     // #nosec G101 -- ABI method signature
	getTransferMetadataMethod = "getTransferMetadata(bytes32)"
	hasTransferMetadataMethod = "hasTransferMetadata(bytes32)"
	getTokenRequestHashMethod = "getTokenRequestHash(bytes32)"
)

// contractReader performs the driver's read-only calls against a TMS's TokenState clone. It is the
// shared plumbing behind the query methods on Network: resolve a token id, call, decode.
type contractReader struct {
	client     client.EVMClient
	tokenState client.Address
	blockTag   string
}

func newContractReader(evmClient client.EVMClient, tokenState client.Address, blockTag string) *contractReader {
	if blockTag == "" {
		blockTag = client.BlockTagFinalized
	}

	return &contractReader{client: evmClient, tokenState: tokenState, blockTag: blockTag}
}

// tokenData returns the stored bytes of a token, or empty if it does not exist.
func (r *contractReader) tokenData(ctx context.Context, id *token.ID) ([]byte, error) {
	if id == nil {
		return nil, errors.New("nil token id")
	}
	tokenID, err := tokenIDOf(id)
	if err != nil {
		return nil, err
	}
	raw, err := r.client.Call(ctx, r.tokenState, abi.EncodeBytes32Call(getTokenMethod, tokenID), r.blockTag)
	if err != nil {
		return nil, errors.Wrapf(err, "getToken failed for [%s:%d]", id.TxId, id.Index)
	}

	return abi.DecodeBytes(raw)
}

// spent reports, for each token id, whether it has been spent. It calls the contract's batch method
// so a wallet checking many tokens costs one round trip.
//
// The contract deletes a token when it is spent, so it answers by whether the token is still stored.
func (r *contractReader) spent(ctx context.Context, ids []*token.ID) ([]bool, error) {
	tokenIDs := make([][32]byte, len(ids))
	for i, id := range ids {
		if id == nil {
			return nil, errors.Errorf("nil token id at index %d", i)
		}
		tokenID, err := tokenIDOf(id)
		if err != nil {
			return nil, err
		}
		tokenIDs[i] = tokenID
	}

	raw, err := r.client.Call(
		ctx,
		r.tokenState,
		abi.EncodeCall(areTokensSpentMethod, abi.Bytes32Array(tokenIDs)),
		r.blockTag,
	)
	if err != nil {
		return nil, errors.Wrap(err, "areTokensSpent failed")
	}
	out, err := abi.DecodeBoolArray(raw)
	if err != nil {
		return nil, err
	}
	if len(out) != len(ids) {
		return nil, errors.Errorf("areTokensSpent returned %d results for %d ids", len(out), len(ids))
	}

	return out, nil
}

// publicParameters returns the public parameters currently stored on chain.
func (r *contractReader) publicParameters(ctx context.Context) ([]byte, error) {
	raw, err := r.client.Call(ctx, r.tokenState, abi.MethodID(getPublicParametersMethod), r.blockTag)
	if err != nil {
		return nil, errors.Wrap(err, "getPublicParameters failed")
	}

	return abi.DecodeBytes(raw)
}

// transferMetadata returns the value stored for a transfer metadata key, or empty if unset.
func (r *contractReader) transferMetadata(ctx context.Context, key [32]byte) ([]byte, error) {
	raw, err := r.client.Call(ctx, r.tokenState, abi.EncodeBytes32Call(getTransferMetadataMethod, key), r.blockTag)
	if err != nil {
		return nil, errors.Wrap(err, "getTransferMetadata failed")
	}

	return abi.DecodeBytes(raw)
}

// hasTransferMetadata reports whether key has been recorded on chain (including with an empty value).
func (r *contractReader) hasTransferMetadata(ctx context.Context, key [32]byte) (bool, error) {
	raw, err := r.client.Call(ctx, r.tokenState, abi.EncodeBytes32Call(hasTransferMetadataMethod, key), r.blockTag)
	if err != nil {
		return false, errors.Wrap(err, "hasTransferMetadata failed")
	}
	if len(raw) != 32 {
		return false, errors.Errorf("hasTransferMetadata: expected 32-byte bool word, got %d bytes", len(raw))
	}
	v, err := abi.DecodeUint64(raw)
	if err != nil {
		return false, err
	}
	if v > 1 {
		return false, errors.Errorf("hasTransferMetadata: invalid bool value %d", v)
	}

	return v == 1, nil
}

// TokenRequestHash returns the token-request hash recorded for an anchor, and whether the anchor has
// been applied at all. The contract records it as the last step of applyStateDelta and a failed apply
// reverts the whole transaction, so a recorded hash proves the transition was committed. It satisfies
// the finality manager's StateReader.
func (r *contractReader) TokenRequestHash(ctx context.Context, anchor [32]byte) ([]byte, bool, error) {
	raw, err := r.client.Call(ctx, r.tokenState, abi.EncodeBytes32Call(getTokenRequestHashMethod, anchor), r.blockTag)
	if err != nil {
		return nil, false, errors.Wrap(err, "getTokenRequestHash failed")
	}
	hash, err := abi.DecodeBytes32(raw)
	if err != nil {
		return nil, false, err
	}
	if hash == ([32]byte{}) {
		return nil, false, nil
	}

	return hash[:], true, nil
}

// tokenIDOf resolves an SDK token id to its addressable on-chain id, the same derivation the
// translator and the contract use.
func tokenIDOf(id *token.ID) ([32]byte, error) {
	anchor, err := keys.AnchorFromTxID(id.TxId)
	if err != nil {
		return [32]byte{}, errors.Wrapf(err, "invalid token anchor [%s]", id.TxId)
	}

	return keys.ComputeTokenID(anchor, id.Index), nil
}
