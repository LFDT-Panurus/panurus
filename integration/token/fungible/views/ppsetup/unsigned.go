/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ppsetup

import (
	"encoding/json"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/services/endorser"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/comm/session"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/viewservice"
	"google.golang.org/protobuf/encoding/protowire"
)

// UnsignedSetupPublicParams describes an unsigned public-parameters setup request sent directly
// to FSC endorsers without an issuer authorization signature, bypassing the channel-key
// precondition so the proposal still reaches endorsers when the Fabric peer is unreachable.
type UnsignedSetupPublicParams struct {
	// Network is the name of the target network.
	Network string
	// Channel is the name of the target channel.
	Channel string
	// Namespace is the target namespace whose public parameters are being set up.
	Namespace string
	// PublicParamsRaw is the raw, serialized public parameters to submit.
	PublicParamsRaw []byte
	// Endorsers lists the FSC node names of the endorsers to contact.
	Endorsers []string
	// Timeout bounds how long to wait for endorsement collection.
	Timeout time.Duration
}

// unsignedSetupPublicParamsView submits an unsigned public-parameters setup proposal to the
// named FSC endorsers. If endorsement succeeds, it broadcasts the endorsed envelope to the
// ordering service.
type unsignedSetupPublicParamsView struct {
	*UnsignedSetupPublicParams
}

// Call implements view.View.
func (v *unsignedSetupPublicParamsView) Call(ctx view.Context) (any, error) {
	nw := network.GetInstance(ctx, v.Network, v.Channel)
	if nw == nil {
		return nil, errors.Errorf("network not found for [%s:%s]", v.Network, v.Channel)
	}
	fns, err := fabric.GetFabricNetworkService(ctx, v.Network)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed getting fabric network service [%s]", v.Network)
	}
	fabricProvider, err := fabric.GetNetworkServiceProvider(ctx)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed getting fabric network service provider")
	}
	tmsp := token.GetManagementServiceProvider(ctx)
	es, err := endpoint.GetService(ctx)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed getting endpoint service")
	}

	endorsers := make([]view.Identity, 0, len(v.Endorsers))
	for _, name := range v.Endorsers {
		id, err := es.GetIdentity(name, nil)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed resolving endorser identity [%s]", name)
		}
		endorsers = append(endorsers, id)
	}

	tmsID := token.TMSID{
		Network:   v.Network,
		Channel:   v.Channel,
		Namespace: v.Namespace,
	}
	signer := nw.LocalMembership().DefaultIdentity()
	txID := driver.TxID{Creator: signer}

	wrappedES := &channelKeyOptionalEndorserService{
		EndorserService: endorsement.NewEndorserService(tmsp, fabricProvider),
		timeout:         v.Timeout,
	}

	vm, err := viewservice.GetManager(ctx)
	if err != nil {
		return nil, errors.WithMessage(err, "failed getting view manager")
	}

	envBoxed, err := vm.InitiateView(ctx.Context(), fsc.NewSetupPublicParamsView(
		tmsID,
		txID,
		v.PublicParamsRaw,
		nil,
		endorsers,
		wrappedES,
	))
	if err != nil {
		return nil, err
	}
	env, ok := envBoxed.(driver.Envelope)
	if !ok {
		return nil, errors.Errorf("expected driver.Envelope, got [%T]", envBoxed)
	}

	if err := fns.Ordering().Broadcast(ctx.Context(), env); err != nil {
		return nil, errors.WithMessagef(err, "failed broadcasting unsigned setup envelope")
	}

	return env.TxID(), nil
}

// UnsignedSetupPublicParamsViewFactory creates instances of unsignedSetupPublicParamsView.
type UnsignedSetupPublicParamsViewFactory struct{}

// NewView implements view.Factory.
func (p *UnsignedSetupPublicParamsViewFactory) NewView(in []byte) (view.View, error) {
	f := &unsignedSetupPublicParamsView{UnsignedSetupPublicParams: &UnsignedSetupPublicParams{}}
	if err := json.Unmarshal(in, f.UnsignedSetupPublicParams); err != nil {
		return nil, errors.WithMessagef(err, "failed unmarshalling input")
	}

	return f, nil
}

// channelKeyOptionalEndorserService wraps endorsement.EndorserService and overrides
// CollectEndorsements to omit the channel-key precondition and strip the "Key" routing metadata
// field from the wire envelope. This lets the proposal reach endorsers even when the Fabric peer
// that serves genesis-block lookups is stopped.
type channelKeyOptionalEndorserService struct {
	*endorsement.EndorserService
	timeout time.Duration
}

func (c *channelKeyOptionalEndorserService) CollectEndorsements(
	viewCtx view.Context,
	tx *endorser.Transaction,
	timeout time.Duration,
	parties ...view.Identity,
) error {
	if c.timeout > 0 {
		timeout = c.timeout
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	stateRaw, err := tx.Bytes()
	if err != nil {
		return errors.WithMessage(err, "failed serializing transaction")
	}
	stateRaw, err = stripChannelKey(stateRaw)
	if err != nil {
		return errors.WithMessage(err, "failed stripping channel key")
	}
	wireRaw, err := endorser.WireBytes(tx, stateRaw)
	if err != nil {
		return errors.WithMessage(err, "failed encoding transaction")
	}

	fns, err := fabric.GetFabricNetworkService(viewCtx, tx.Network())
	if err != nil {
		return errors.WithMessagef(err, "fabric network service [%s] not found", tx.Network())
	}
	tm := fns.TransactionManager()
	ch, err := fns.Channel(tx.Channel())
	if err != nil {
		return errors.Wrapf(err, "failed getting channel [%s:%s]", tx.Network(), tx.Channel())
	}
	mspManager := ch.MSPManager()
	endpoints, err := endpoint.GetService(viewCtx)
	if err != nil {
		return errors.WithMessage(err, "failed getting endpoint service")
	}

	for _, party := range parties {
		s, err := session.NewJSON(viewCtx, viewCtx.Initiator(), party)
		if err != nil {
			return errors.Wrapf(err, "failed opening session with [%s]", party)
		}
		if err := s.SendRaw(viewCtx.Context(), wireRaw); err != nil {
			return errors.Wrapf(err, "failed sending proposal to [%s]", party)
		}
		reply, err := s.ReceiveRawWithTimeout(viewCtx.Context(), timeout)
		if err != nil {
			return errors.Wrapf(err, "got failure from [%s]", party)
		}
		prs, err := decodeEndorsementResponse(reply)
		if err != nil {
			return errors.Wrapf(err, "failed decoding endorsement response from [%s]", party)
		}
		for _, pr := range prs {
			proposalResponse, err := tm.NewProposalResponseFromBytes(pr)
			if err != nil {
				return errors.Wrap(err, "failed unmarshalling received proposal response")
			}
			endorserID := view.Identity(proposalResponse.Endorser())
			if !endorserID.Equal(party) && !endpoints.IsBoundTo(viewCtx.Context(), endorserID, party) {
				return errors.Errorf("invalid endorsement, expected one signed by [%s]", party)
			}
			if err := proposalResponse.VerifyEndorsement(mspManager); err != nil {
				return errors.Wrapf(err, "failed to verify endorsement signature for party [%s]", party)
			}
			if err := tx.AppendProposalResponse(proposalResponse); err != nil {
				return errors.Wrapf(err, "failed appending response from [%s]", party)
			}
		}
	}

	return nil
}

// stripChannelKey removes the optional "Key" routing-disambiguation field from a marshalled
// FSC WrappedTransaction JSON envelope so receivers without a live peer connection build the
// transaction on their default network instead of failing on genesis-hash lookup.
func stripChannelKey(raw []byte) ([]byte, error) {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	delete(env, "Key")

	return json.Marshal(env)
}

// decodeEndorsementResponse decodes FSC's endorsement responder reply in all three wire formats:
// JSON [][]byte array, JSON {"ProposalResponses": ...} object, and protobuf EndorsementResponse
// (repeated bytes proposal_responses = 1).
func decodeEndorsementResponse(raw []byte) ([][]byte, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty endorsement response")
	}
	switch raw[0] {
	case '[', 'n':
		var prs [][]byte
		if err := json.Unmarshal(raw, &prs); err != nil {
			return nil, errors.Wrap(err, "failed unmarshalling JSON array endorsement response")
		}

		return prs, nil
	case '{':
		var resp struct {
			ProposalResponses [][]byte
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, errors.Wrap(err, "failed unmarshalling JSON object endorsement response")
		}

		return resp.ProposalResponses, nil
	default:
		var prs [][]byte
		b := raw
		for len(b) > 0 {
			num, typ, n := protowire.ConsumeTag(b)
			if n < 0 {
				return nil, errors.Errorf("failed decoding protobuf endorsement response: %v", protowire.ParseError(n))
			}
			b = b[n:]
			if num == 1 && typ == protowire.BytesType {
				val, vn := protowire.ConsumeBytes(b)
				if vn < 0 {
					return nil, errors.Errorf("failed decoding proposal response bytes: %v", protowire.ParseError(vn))
				}
				prs = append(prs, val)
				b = b[vn:]
			} else {
				vn := protowire.ConsumeFieldValue(num, typ, b)
				if vn < 0 {
					return nil, errors.Errorf("failed skipping protobuf field: %v", protowire.ParseError(vn))
				}
				b = b[vn:]
			}
		}

		return prs, nil
	}
}
