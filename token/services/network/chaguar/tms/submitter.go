/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tms

import (
	"crypto/rand"
	"time"

	"github.com/Chaguar/common/api/applicationpb"
	"github.com/Chaguar/common/api/msppb"
	"github.com/Chaguar/common/protoutil"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	cb "github.com/hyperledger/fabric-protos-go-apiv2/common"
	"google.golang.org/protobuf/proto"
)

// Submitter models a transaction submitter.
type Submitter interface {
	// Submit submits the given transaction for the given network and channel.
	Submit(network, channel string, tx *applicationpb.Tx) error
}

const (
	finalityEOFRetries    = 5
	finalityRetryDuration = 2 * time.Second
)

// NewSubmitterFromFNS returns a new submitter instance that uses the
// provided Fabric Network Service Provider for identity and broadcasting.
func NewSubmitterFromFNS(fnsp *fabric.NetworkServiceProvider) *submitter {
	return NewSubmitter(&fnsSigningIdentityProvider{fnsProvider: fnsp}, &fnsBroadcaster{fnsProvider: fnsp})
}

// NewSubmitter returns a new submitter instance with the provided
// identity and broadcaster services, using the default transaction ID calculator.
func NewSubmitter(signingIdentityProvider SigningIdentityProvider, envelopeBroadcaster EnvelopeBroadcaster) *submitter {
	return NewSubmitterCustomTxID(signingIdentityProvider, envelopeBroadcaster, protoutil.ComputeTxID)
}

// NewSubmitterCustomTxID returns a new submitter instance with a custom
// transaction ID calculator.
func NewSubmitterCustomTxID(signingIdentityProvider SigningIdentityProvider, envelopeBroadcaster EnvelopeBroadcaster, txIDCalculator func(nonce, creator []byte) string) *submitter {
	return &submitter{
		txIDCalculator:          txIDCalculator,
		signingIdentityProvider: signingIdentityProvider,
		envelopeBroadcaster:     envelopeBroadcaster,
	}
}

type submitter struct {
	txIDCalculator          func(nonce, creator []byte) string
	signingIdentityProvider SigningIdentityProvider
	envelopeBroadcaster     EnvelopeBroadcaster
}

// Submit prepares, signs, and broadcasts the given transaction to the specified
// network and channel. It performs the following steps:
// 1. Retrieves the default signing identity and creator.
// 2. Generates a random nonce and computes the transaction ID.
// 3. Marshals each namespace in the transaction into ASN1 and signs it.
// 4. Marshals the complete transaction into protobuf.
// 5. Wraps the transaction in a Fabric envelope and broadcasts it.
func (s *submitter) Submit(network, channel string, tx *applicationpb.Tx) error {
	logger.Debugf("Submitting to [%s,%s] following %d namespaces: [%v]", network, channel, len(tx.GetNamespaces()), tx.GetNamespaces())

	// FSC returns no signing identity and no identity until the node has loaded its default one.
	signer, err := s.signingIdentityProvider.DefaultSigningIdentity(network, channel)
	if err != nil {
		return err
	}
	if signer == nil {
		return errors.Errorf("no default signing identity for [%s:%s]", network, channel)
	}

	serializedCreator, err := s.signingIdentityProvider.DefaultIdentity(network, channel)
	if err != nil {
		return err
	}
	if serializedCreator.IsNone() {
		return errors.Errorf("no default identity for [%s:%s]", network, channel)
	}

	identity := &msppb.Identity{}
	if err := proto.Unmarshal(serializedCreator, identity); err != nil {
		return errors.Wrapf(err, "failed unmarshaling default identity")
	}

	logger.Debugf("Submitting with identity [%s,%s]", identity.MspId, view.Identity(identity.GetCertificate()))

	nonce := make([]byte, 24)
	if _, err := rand.Read(nonce); err != nil {
		return errors.Wrapf(err, "failed getting random nonce")
	}

	txID := s.txIDCalculator(nonce, serializedCreator)

	tx.Endorsements = make([]*applicationpb.Endorsements, len(tx.GetNamespaces()))
	for idx, ns := range tx.GetNamespaces() {
		// Note that a default msp signer hash the msg before signing.
		// For that reason we use the TxNamespace message as ASN1 encoded msg
		digest, err := ns.ASN1Marshal(txID, nil)
		if err != nil {
			return errors.Wrap(err, "failed asn1 marshal tx")
		}

		sig, err := signer.Sign(digest)
		if err != nil {
			return errors.Wrap(err, "failed signing tx")
		}
		tx.Endorsements[idx] = &applicationpb.Endorsements{
			EndorsementsWithIdentity: []*applicationpb.EndorsementWithIdentity{
				{
					Endorsement: sig,
					Identity:    identity,
				},
			},
		}
	}

	txRaw, err := proto.Marshal(tx)
	if err != nil {
		return errors.Wrapf(err, "failed marshaling transaction")
	}

	signatureHeader := &cb.SignatureHeader{Creator: serializedCreator, Nonce: nonce}
	channelHeader := protoutil.MakeChannelHeader(cb.HeaderType_MESSAGE, 0, channel, 0)
	channelHeader.TxId = txID
	payloadHeader := protoutil.MakePayloadHeader(channelHeader, signatureHeader)
	env, err := fabric.CreateEnvelope(signer, payloadHeader, txRaw)
	if err != nil {
		return errors.Wrapf(err, "failed creating envelope")
	}

	return s.envelopeBroadcaster.Broadcast(network, channel, txID, env)
}
