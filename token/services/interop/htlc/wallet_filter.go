/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package htlc

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/collections/iterators"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
)

// SelectFunction is the prototype of a function to select pairs (token,script)
type SelectFunction = func(*token.UnspentToken, *Script) (bool, error)

// PreImageSelector selects htlc-tokens that match a given pre-image
type PreImageSelector struct {
	preImage []byte
}

func (f *PreImageSelector) Filter(tok *token.UnspentToken, script *Script) (bool, error) {
	logger.Debugf("token [%s,%s,%s,%s] contains a script? Yes", tok.Id, view.Identity(tok.Owner).UniqueID(), tok.Type, tok.Quantity)

	// Image validates both the hash and the encoding function before using them: the script comes
	// from a token owner field, and an out-of-range value for either makes New() return nil, which
	// would panic the selector rather than skip the token.
	h, err := script.HashInfo.Image(f.preImage)
	if err != nil {
		logger.Errorf("cannot compute the image of the pre-image for token [%s]: %v", tok.Id, err)

		return false, nil
	}

	logger.Debugf("searching for script matching (pre-image, image) = (%s,%s)", logging.Base64(f.preImage), logging.Base64(h))

	// does the preimage match?
	logger.Debugf("token [%s,%s,%s,%s] does hashes match?", tok.Id, view.Identity(tok.Owner), tok.Type, tok.Quantity, logging.Base64(h), logging.Base64(script.HashInfo.Hash))

	return bytes.Equal(h, script.HashInfo.Hash), nil
}

// SelectExpired selects expired htlc-tokens
func SelectExpired(tok *token.UnspentToken, script *Script) (bool, error) {
	logger.Debugf("token [%s,%s,%s,%s] contains a script? Yes", tok.Id, view.Identity(tok.Owner).UniqueID(), tok.Type, tok.Quantity)
	now := time.Now()
	logger.Debugf("[%v]<=[%v], sender [%s], recipient [%s]?", script.Deadline, now, script.Sender.UniqueID(), script.Recipient.UniqueID())

	return script.Deadline.Before(now), nil
}

// SelectNonExpired selects non-expired htlc-tokens
func SelectNonExpired(tok *token.UnspentToken, script *Script) (bool, error) {
	now := time.Now()
	logger.Debugf("[%v]>=[%v], sender [%s], recipient [%s]?", script.Deadline, now, script.Sender.UniqueID(), script.Recipient.UniqueID())

	return script.Deadline.After(now), nil
}

// SelectAll selects all htlc-tokens regardless of deadline expiration
func SelectAll(tok *token.UnspentToken, script *Script) (bool, error) {
	return true, nil
}

// ExpiredAndHashSelector selects expired htlc-tokens with a specific hash
type ExpiredAndHashSelector struct {
	Hash []byte
}

func (s *ExpiredAndHashSelector) Select(tok *token.UnspentToken, script *Script) (bool, error) {
	logger.Debugf("token [%s,%s,%s,%s] contains a script? Yes", tok.Id, view.Identity(tok.Owner).UniqueID(), tok.Type, tok.Quantity)
	now := time.Now()
	logger.Debugf("[%v]<=[%v], sender [%s], recipient [%s]?", script.Deadline, now, script.Sender.UniqueID(), script.Recipient.UniqueID())

	return script.Deadline.Before(now) && bytes.Equal(script.HashInfo.Hash, s.Hash), nil
}

func IsScript(selector SelectFunction) iterators.Predicate[*token.UnspentToken] {
	return func(tok *token.UnspentToken) bool {
		owner, err := identity.UnmarshalTypedIdentity(tok.Owner)
		if err != nil {
			logger.Debugf("Is Mine [%s,%s,%s]? No, failed unmarshalling [%s]", view.Identity(tok.Owner), tok.Type, tok.Quantity, err)

			return false
		}
		if owner.Type != ScriptType {
			return false
		}

		script := &Script{}
		if err := json.Unmarshal(owner.Identity, script); err != nil {
			logger.Debugf("token [%s,%s,%s,%s] contains a script? No", tok.Id, view.Identity(tok.Owner).UniqueID(), tok.Type, tok.Quantity)

			return false
		}
		if script.Sender.IsNone() {
			logger.Debugf("token [%s,%s,%s,%s] contains a script? No", tok.Id, view.Identity(tok.Owner).UniqueID(), tok.Type, tok.Quantity)

			return false
		}
		logger.Debugf("token [%s,%s,%s,%s] contains a script? Yes", tok.Id, view.Identity(tok.Owner).UniqueID(), tok.Type, tok.Quantity)

		pickItem, err := selector(tok, script)
		if err != nil {
			logger.Errorf("failed to select (token,script)[%v:%v] pair: %w", tok, script, err)

			return false
		}

		return pickItem
	}
}
