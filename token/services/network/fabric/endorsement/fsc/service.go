/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fsc

import (
	"crypto/sha256"
	"encoding/binary"
	"math/rand"
	"strings"

	"github.com/LFDT-Panurus/panurus/token"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
)

var (
	logger = logging.MustGetLogger()
)

const (
	AmIAnEndorserKey = "services.network.fabric.fsc_endorsement.endorser"
	EndorsersKey     = "services.network.fabric.fsc_endorsement.endorsers"
	PolicyType       = "services.network.fabric.fsc_endorsement.policy.type"

	OneOutNPolicy   = "1outn"
	AllPolicy       = "all"
	NamespacePolicy = "namespace"
)

type EndorsementService struct {
	TmsID                         token.TMSID
	Endorsers                     []view.Identity
	ViewManager                   ViewManager
	PolicyType                    string
	EndorserService               EndorserService
	EndorserSelector              EndorserSelector
	TokenManagementSystemProvider TokenManagementSystemProvider
}

func NewEndorsementService(
	namespaceProcessor NamespaceTxProcessor,
	tmsID token.TMSID,
	configuration tdriver.Configuration,
	responders *ResponderRegistrar,
	viewManager ViewManager,
	identityProvider IdentityProvider,
	keyTranslator translator.KeyTranslator,
	getTranslator TranslatorProviderFunc,
	endorserService EndorserService,
	tokenManagementSystemProvider TokenManagementSystemProvider,
	storageProvider StorageProvider,
	channelProvider ChannelProvider,
	endorserSelector EndorserSelector,
	ppValidator PublicParamsValidator,
) (*EndorsementService, error) {
	policyType := strings.ToLower(strings.TrimSpace(configuration.GetString(PolicyType)))
	if len(policyType) == 0 {
		policyType = AllPolicy
	}
	switch policyType {
	case AllPolicy, OneOutNPolicy, NamespacePolicy:
	default:
		return nil, errors.Errorf("unsupported endorsement policy type [%s] for [%s]", policyType, tmsID)
	}
	if policyType == NamespacePolicy && endorserSelector == nil {
		return nil, errors.Errorf("namespace endorsement policy requires a non-nil endorser selector for [%s]", tmsID)
	}

	if configuration.GetBool(AmIAnEndorserKey) {
		logger.Debug("this node is an endorser, prepare it...")
		if err := namespaceProcessor.EnableTxProcessing(tmsID); err != nil {
			return nil, errors.WithMessagef(err, "failed to add namespace to committer [%s]", tmsID)
		}
		if err := responders.Register(tmsID, getTranslator, func(get TMSTranslatorProviderFunc, enabled func(token.TMSID) bool) view.View {
			return NewResponderView(
				keyTranslator,
				get,
				endorserService,
				tokenManagementSystemProvider,
				storageProvider,
				channelProvider,
				ppValidator,
				enabled,
			)
		}); err != nil {
			return nil, err
		}
	} else {
		logger.Debugf("this node is an not endorser, is key set? [%v].", configuration.IsSet(AmIAnEndorserKey))
	}

	var endorserIDs []string
	if err := configuration.UnmarshalKey(EndorsersKey, &endorserIDs); err != nil {
		return nil, errors.WithMessagef(err, "failed to load endorsers")
	}
	logger.Debugf("defined [%s] as endorsers for [%s]", endorserIDs, tmsID)
	if len(endorserIDs) == 0 {
		return nil, errors.Errorf("no endorsers found for [%s]", tmsID)
	}
	endorsers := make([]view.Identity, 0, len(endorserIDs))
	for _, id := range endorserIDs {
		endorserID, err := identityProvider.Identity(id)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed to get identity for endorser [%s]", id)
		} else {
			endorsers = append(endorsers, endorserID)
		}
	}

	return &EndorsementService{
		Endorsers:                     endorsers,
		TmsID:                         tmsID,
		ViewManager:                   viewManager,
		PolicyType:                    policyType,
		EndorserService:               endorserService,
		EndorserSelector:              endorserSelector,
		TokenManagementSystemProvider: tokenManagementSystemProvider,
	}, nil
}

// selectEndorsers returns the set of endorsers to contact according to the configured policy type.
func (e *EndorsementService) selectEndorsers(context view.Context) ([]view.Identity, error) {
	switch e.PolicyType {
	case OneOutNPolicy:
		if len(e.Endorsers) == 0 {
			return nil, errors.Errorf("no endorsers configured for [%s]", e.TmsID)
		}

		return []view.Identity{e.Endorsers[rand.Intn(len(e.Endorsers))]}, nil
	case AllPolicy:
		if len(e.Endorsers) == 0 {
			return nil, errors.Errorf("no endorsers configured for [%s]", e.TmsID)
		}

		return e.Endorsers, nil
	case NamespacePolicy:
		if e.EndorserSelector == nil {
			return nil, errors.Errorf("namespace endorsement policy requires a non-nil endorser selector for [%s]", e.TmsID)
		}
		selected, err := e.EndorserSelector.SelectEndorsers(context.Context(), e.TmsID, e.Endorsers)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed selecting endorsers by namespace policy")
		}

		return selected, nil
	default:
		return nil, errors.Errorf("unsupported endorsement policy type [%s] for [%s]", e.PolicyType, e.TmsID)
	}
}

func (e *EndorsementService) Endorse(context view.Context, requestRaw []byte, signer view.Identity, txID driver.TxID, metadata driver.TransientMap) (driver.Envelope, error) {
	endorsers, err := e.selectEndorsers(context)
	if err != nil {
		return nil, err
	}
	logger.DebugfContext(context.Context(), "request approval via panurus endorsers with policy [%s]: [%d]...", e.PolicyType, len(endorsers))

	envBoxed, err := e.ViewManager.InitiateView(context.Context(), NewRequestApprovalView(
		e.TmsID,
		txID,
		requestRaw,
		nil,
		endorsers,
		e.EndorserService,
		metadata,
	))
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to request approval")
	}
	env, ok := envBoxed.(driver.Envelope)
	if !ok {
		return nil, errors.Errorf("expected driver.Envelope, got [%T]", envBoxed)
	}

	return env, nil
}

// SetupPublicParams submits new/updated public parameters for endorsement, following the same
// endorser-selection policy used by Endorse. On re-setup of a namespace that already has a TMS,
// the submission is signed with a locally-held current-issuer wallet, so the responder can
// authorize the change; first-time setup carries no signature.
func (e *EndorsementService) SetupPublicParams(context view.Context, publicParamsRaw []byte, signer view.Identity, txID driver.TxID) (driver.Envelope, error) {
	endorsers, err := e.selectEndorsers(context)
	if err != nil {
		return nil, err
	}
	logger.DebugfContext(context.Context(), "request public params setup via panurus endorsers with policy [%s]: [%d]...", e.PolicyType, len(endorsers))

	var ppSig *PublicParamsSignature
	tms, err := e.TokenManagementSystemProvider.GetManagementService(token.WithTMSID(e.TmsID))
	switch {
	case err == nil:
		ppSig, err = signPublicParamsWithCurrentIssuer(context, tms, publicParamsRaw)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed to sign public parameters for re-setup of [%s]", e.TmsID)
		}
	case errors.Is(err, token.ErrTMSNotFound):
		// first-time setup: no existing TMS to be authorized by, no signature needed
	default:
		return nil, errors.WithMessagef(err, "failed to look up tms [%s] for public params setup", e.TmsID)
	}

	envBoxed, err := e.ViewManager.InitiateView(context.Context(), NewSetupPublicParamsView(
		e.TmsID,
		txID,
		publicParamsRaw,
		ppSig,
		endorsers,
		e.EndorserService,
	))
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to request public params setup")
	}
	env, ok := envBoxed.(driver.Envelope)
	if !ok {
		return nil, errors.Errorf("expected driver.Envelope, got [%T]", envBoxed)
	}

	return env, nil
}

const publicParamsReSetupDomain = "panurus.fsc.public_params.resetup.v1"

// publicParamsReSetupPayload builds a domain-separated digest binding the re-setup authorization
// signature to the target TMSID, the SHA-256 hash of the current public parameters, and the
// SHA-256 hash of the proposed public parameters, preventing cross-TMS replay and version
// downgrade attacks.
func publicParamsReSetupPayload(tmsID token.TMSID, prevPPHash, newPPRaw []byte) []byte {
	h := sha256.New()
	writeField := func(b []byte) {
		var lenBuf [8]byte
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(b)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write(b)
	}
	writeField([]byte(publicParamsReSetupDomain))
	writeField([]byte(tmsID.Network))
	writeField([]byte(tmsID.Channel))
	writeField([]byte(tmsID.Namespace))
	writeField(prevPPHash)
	newHash := sha256.Sum256(newPPRaw)
	writeField(newHash[:])

	return h.Sum(nil)
}

// currentPublicParamsHash returns the SHA-256 digest of the TMS's active raw public parameters.
// It prefers PublicParametersManager().PublicParamsHash() (computed over the exact raw ledger
// bytes) over re-serializing via PublicParameters.Serialize(), because protobuf map fields such
// as ExtraData are not marshaled deterministically. It falls back to hashing Serialize() only
// when the manager has no precomputed hash.
func currentPublicParamsHash(tms *token.ManagementService) ([]byte, error) {
	if ppm := tms.PublicParametersManager(); ppm != nil {
		if h := ppm.PublicParamsHash(); len(h) != 0 {
			return h, nil
		}
	}
	currentPP := tms.PublicParameters()
	if currentPP == nil {
		return nil, errors.Errorf("no current public parameters found for [%s]", tms.ID())
	}
	raw, err := currentPP.Serialize()
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to serialize current public parameters for [%s]", tms.ID())
	}
	sum := sha256.Sum256(raw)

	return sum[:], nil
}

// signPublicParamsWithCurrentIssuer produces a detached signature over the domain-separated
// re-setup payload using a locally held signer for one of the current public parameters' issuers.
func signPublicParamsWithCurrentIssuer(context view.Context, tms *token.ManagementService, ppRaw []byte) (*PublicParamsSignature, error) {
	currentPP := tms.PublicParameters()
	if currentPP == nil {
		return nil, errors.Errorf("no current public parameters found for [%s]", tms.ID())
	}
	issuers := currentPP.Issuers()
	if len(issuers) == 0 {
		return nil, errors.Errorf("no issuers defined in current public parameters for [%s]", tms.ID())
	}
	currentPPHash, err := currentPublicParamsHash(tms)
	if err != nil {
		return nil, err
	}
	payload := publicParamsReSetupPayload(tms.ID(), currentPPHash, ppRaw)

	var lastErr error
	for _, id := range issuers {
		wallet, err := tms.WalletManager().IssuerWallet(context.Context(), id)
		if err != nil {
			lastErr = err

			continue
		}
		signer, err := wallet.GetSigner(context.Context(), id)
		if err != nil {
			lastErr = err

			continue
		}
		sigma, err := signer.Sign(payload)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed to sign public parameters with issuer [%s]", id)
		}

		return &PublicParamsSignature{SignerIdentity: view.Identity(id), Signature: sigma}, nil
	}

	return nil, errors.WithMessagef(lastErr, "no local signer found for any current issuer of [%s]", tms.ID())
}
