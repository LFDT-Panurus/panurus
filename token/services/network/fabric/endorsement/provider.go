/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"context"
	"time"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network/common"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	config2 "github.com/LFDT-Panurus/panurus/token/services/network/fabric/config"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc"
	"github.com/LFDT-Panurus/panurus/token/services/storage/endorserdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/lazy"
	"github.com/hyperledger-labs/fabric-smart-client/platform/chaguar"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/services/endorser"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/comm/session"
)

const (
	// FSCEndorsementKey selects FSC endorsement for a TMS. It is an alias of the
	// configuration package's key, which the endorser-selection policy also reads.
	FSCEndorsementKey = config2.FSCEndorsementKey
)

var logger = logging.MustGetLogger()

type ServiceProvider struct {
	lazy.Provider[token2.TMSID, Service]
}

func NewServiceProvider(
	fnsp *fabric.NetworkServiceProvider,
	tmsp *token2.ManagementServiceProvider,
	configService common.Configuration,
	viewManager fsc.ViewManager,
	viewRegistry fsc.ViewRegistry,
	identityProvider fsc.IdentityProvider,
	keyTranslator translator.KeyTranslator,
	storeServiceManager endorserdb.StoreServiceManager,
	ppValidator fsc.PublicParamsValidator,
) *ServiceProvider {
	l := &loader{
		fnsp:                fnsp,
		tmsp:                tmsp,
		configService:       configService,
		viewManager:         viewManager,
		responders:          fsc.NewResponderRegistrar(viewRegistry),
		identityProvider:    identityProvider,
		keyTranslator:       keyTranslator,
		storeServiceManager: storeServiceManager,
		fabricProvider:      fnsp,
		ppValidator:         ppValidator,
	}

	return &ServiceProvider{Provider: lazy.NewProvider(l.load)}
}

type Service interface {
	Endorse(context view.Context, requestRaw []byte, signer view.Identity, txID driver.TxID, metadata driver.TransientMap) (driver.Envelope, error)
	// SetupPublicParams submits new or updated public parameters for a namespace to the
	// endorsement service, following the same endorser-selection policy used by Endorse.
	SetupPublicParams(context view.Context, publicParamsRaw []byte, signer view.Identity, txID driver.TxID) (driver.Envelope, error)
}

type loader struct {
	tmsp                *token2.ManagementServiceProvider
	fnsp                *fabric.NetworkServiceProvider
	configService       common.Configuration
	viewManager         fsc.ViewManager
	responders          *fsc.ResponderRegistrar
	identityProvider    fsc.IdentityProvider
	keyTranslator       translator.KeyTranslator
	storeServiceManager endorserdb.StoreServiceManager
	fabricProvider      *fabric.NetworkServiceProvider
	ppValidator         fsc.PublicParamsValidator
}

func (l *loader) load(tmsID token2.TMSID) (Service, error) {
	configuration, err := l.configService.ConfigurationFor(tmsID.Network, tmsID.Channel, tmsID.Namespace)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get configuration for [%s]", tmsID)
	}

	// The selection is validated in both modes, and whether it applies is decided in one
	// place for both this loader and the public-parameters fetcher: contradictory
	// configuration is an operator mistake whichever mode the TMS runs in, and failing
	// here names it instead of leaving it to be discovered later.
	selection, chaincodeEndorsement, err := config2.ResolveEndorserSelection(configuration)
	if err != nil {
		return nil, errors.WithMessagef(err, "invalid endorser selection for [%s]", tmsID)
	}

	if chaincodeEndorsement {
		logger.Debugf("chaincode endorsement enabled...")

		if selection.IsSet() {
			logger.Debugf("endorser selection for [%s]: %s", tmsID, selection.Explain())
		}

		return NewChaincodeEndorsementService(tmsID, selection), nil
	}

	if selection.IsSet() {
		logger.Warnf("endorser selection configured for [%s] but FSC endorsement is enabled; the selection does not apply to FSC endorsers", tmsID)
	}

	logger.Debugf("FSC endorsement enabled...")

	fns, err := l.fabricProvider.FabricNetworkService(tmsID.Network)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get fabric network service for [%s]", tmsID.Network)
	}

	return fsc.NewEndorsementService(
		NewNamespaceTxProcessor(l.fnsp),
		tmsID,
		configuration,
		l.responders,
		l.viewManager,
		fns.IdentityProvider(),
		l.keyTranslator,
		func(txID string, namespace string, rws *fabric.RWSet) (fsc.Translator, error) {
			return translator.New(
				txID,
				translator.NewRWSetWrapper(&fsc.RWSWrapper{Stub: rws}, namespace, txID),
				l.keyTranslator,
			), nil
		},
		NewEndorserService(l.tmsp, l.fabricProvider),
		l.tmsp,
		NewStorageProvider(l.storeServiceManager),
		NewChannelProvider(l.fnsp),
		NewDiscoveryEndorserSelector(NewNetworkDiscoveryProvider(l.fnsp), NewChannelProvider(l.fnsp)),
		l.ppValidator,
	)
}

// ChannelProvider provides access to the MSP manager for a given Fabric network and channel.
type ChannelProvider struct {
	fnsp *fabric.NetworkServiceProvider
}

// NewChannelProvider returns a new ChannelProvider instance.
func NewChannelProvider(fnsp *fabric.NetworkServiceProvider) *ChannelProvider {
	return &ChannelProvider{fnsp: fnsp}
}

// GetMSPManager returns the MSP manager for the given network and channel.
func (c *ChannelProvider) GetMSPManager(network, channel string) (fsc.MSPManager, error) {
	fns, err := c.fnsp.FabricNetworkService(network)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get fabric network service for [%s]", network)
	}
	ch, err := fns.Channel(channel)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get channel [%s] for network [%s]", channel, network)
	}

	return ch.MSPManager(), nil
}

// GetACLProvider returns the MSP manager for the given network and channel.
func (c *ChannelProvider) GetACLProvider(network, channel string) (fsc.ACLProvider, error) {
	fns, err := c.fnsp.FabricNetworkService(network)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get fabric network service for [%s]", network)
	}
	ch, err := fns.Channel(channel)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get channel [%s] for network [%s]", channel, network)
	}

	if fns.ConfigService().DriverName() == chaguar.DriverName {
		return ch.ACLChecker(), nil
	}

	// fabric does not support yet ACL check
	return &noopACLProvider{}, nil
}

// GetChannelKey returns the channel key (platform, channel name, and genesis hash)
// identifying the underlying channel for the given network and channel.
func (c *ChannelProvider) GetChannelKey(ctx context.Context, network, channel string) (*fdriver.ChannelKey, error) {
	fns, err := c.fnsp.FabricNetworkService(network)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get fabric network service for [%s]", network)
	}
	ch, err := fns.Channel(channel)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get channel [%s] for network [%s]", channel, network)
	}

	return ch.ChannelKey(ctx)
}

// NamespaceTxProcessor models a namespace transaction processor for fabric
type NamespaceTxProcessor struct {
	networkServiceProvider *fabric.NetworkServiceProvider
}

// NewNamespaceTxProcessor returns a new instance of NamespaceTxProcessor
func NewNamespaceTxProcessor(networkServiceProvider *fabric.NetworkServiceProvider) *NamespaceTxProcessor {
	return &NamespaceTxProcessor{networkServiceProvider: networkServiceProvider}
}

// EnableTxProcessing signals the fabric committer to process all transactions in the network specified by the given tms id
func (n *NamespaceTxProcessor) EnableTxProcessing(tmsID token2.TMSID) error {
	nw, err := n.networkServiceProvider.FabricNetworkService(tmsID.Network)
	if err != nil {
		return errors.WithMessagef(err, "failed getting fabric network service for [%s]", tmsID.Network)
	}
	ch, err := nw.Channel(tmsID.Channel)
	if err != nil {
		return errors.Wrapf(err, "failed getting channel [%s]", tmsID.Channel)
	}
	committer := ch.Committer()
	logger.Debug("this node is an endorser, prepare it...")
	// if I'm an endorser, I need to process all token transactions
	if err := committer.ProcessNamespace(tmsID.Namespace); err != nil {
		return errors.WithMessagef(err, "failed to add namespace to committer [%s]", tmsID.Namespace)
	}

	return nil
}

// EndorserService wraps the FSC's endorser service
type EndorserService struct {
	tmsProvider    *token2.ManagementServiceProvider
	fabricProvider *fabric.NetworkServiceProvider
}

// NewEndorserService returns a new instance of EndorserService
func NewEndorserService(tmsProvider *token2.ManagementServiceProvider, fabricProvider *fabric.NetworkServiceProvider) *EndorserService {
	return &EndorserService{tmsProvider: tmsProvider, fabricProvider: fabricProvider}
}

func (e *EndorserService) ReceiveTx(ctx view.Context) (*endorser.Transaction, error) {
	_, raw, err := session.ReadFirstMessage(ctx)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to receive transaction for approval")
	}
	tx, err := endorser.NewTransactionFromBytes(ctx, raw)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to received transaction for approval")
	}

	return tx, nil
}

func (e *EndorserService) Endorse(ctx view.Context, tx *endorser.Transaction, identities ...view.Identity) (any, error) {
	return ctx.RunView(endorser.NewEndorsementOnProposalResponderView(tx, identities...))
}

func (e *EndorserService) NewTransaction(context view.Context, opts ...fabric.TransactionOption) (*endorser.Transaction, error) {
	tx, err := endorser.NewTransaction(context, opts...)

	return tx, err
}

// NewTransactionForNetwork creates an endorser transaction on the specified Fabric network
// with the given options, falling back to the default network when network is empty.
func (e *EndorserService) NewTransactionForNetwork(viewCtx view.Context, network string, opts ...fabric.TransactionOption) (*endorser.Transaction, error) {
	if len(network) == 0 {
		return endorser.NewTransaction(viewCtx, opts...)
	}
	if e.fabricProvider == nil {
		return nil, errors.Errorf("fabric network provider is not configured for network [%s]", network)
	}
	if viewCtx == nil {
		return nil, errors.New("view context must be set")
	}
	fNetwork, err := e.fabricProvider.FabricNetworkService(network)
	if err != nil {
		return nil, errors.WithMessagef(err, "fabric network service [%s] not found", network)
	}
	txOpts := make([]fabric.TransactionOption, 0, len(opts)+1)
	txOpts = append(txOpts, fabric.WithTransactionType(fdriver.EndorserTransaction))
	txOpts = append(txOpts, opts...)
	fabricTx, err := fNetwork.TransactionManager().NewTransaction(viewCtx.Context(), txOpts...)
	if err != nil {
		return nil, err
	}
	tx := &endorser.Transaction{
		ServiceProvider: viewCtx,
		Transaction:     fabricTx,
	}
	viewCtx.OnError(tx.Close)

	return tx, nil
}

func (e *EndorserService) CollectEndorsements(ctx view.Context, tx *endorser.Transaction, timeOut time.Duration, endorsers ...view.Identity) error {
	_, err := ctx.RunView(endorser.NewParallelCollectEndorsementsOnProposalView(
		tx,
		endorsers...,
	).WithTimeout(timeOut))

	return err
}

func (e *EndorserService) EndorserID(tmsID token2.TMSID) (view.Identity, error) {
	var endorserIDLabel string
	configuration, err := e.tmsProvider.ConfigurationFor(tmsID)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed getting configuration for [%s]", tmsID)
	}
	if err := configuration.UnmarshalKey("services.network.fabric.fsc_endorsement.id", &endorserIDLabel); err != nil {
		return nil, errors.WithMessagef(err, "failed to load endorserID")
	}
	fns, err := e.fabricProvider.FabricNetworkService(tmsID.Network)
	if err != nil {
		return nil, errors.WithMessagef(err, "cannot find fabric network for [%s]", tmsID.Network)
	}

	var endorserID view.Identity
	if len(endorserIDLabel) == 0 {
		endorserID = fns.LocalMembership().DefaultIdentity()
	} else {
		var err error
		endorserID, err = fns.LocalMembership().GetIdentityByID(context.Background(), endorserIDLabel)
		if err != nil {
			return nil, errors.WithMessagef(err, "cannot find local endorser identity for [%s]", endorserIDLabel)
		}
	}
	if endorserID.IsNone() {
		return nil, errors.Errorf("cannot find local endorser identity for [%s]", endorserIDLabel)
	}
	if _, err := fns.SignerService().GetSigner(endorserID); err != nil {
		return nil, errors.WithMessagef(err, "cannot find fabric signer for identity [%s:%s]", endorserIDLabel, endorserID)
	}

	return endorserID, nil
}

// StorageProvider wraps endorserdb.StoreServiceManager
type StorageProvider struct {
	endorserdb.StoreServiceManager
}

// NewStorageProvider returns a new instance of StorageProvider
func NewStorageProvider(storeServiceManager endorserdb.StoreServiceManager) *StorageProvider {
	return &StorageProvider{StoreServiceManager: storeServiceManager}
}

// GetStorage returns the fsc.Storage instance for the given tms id.
func (s *StorageProvider) GetStorage(id token2.TMSID) (fsc.Storage, error) {
	return s.StoreServiceByTMSId(id)
}

type noopACLProvider struct{}

func (n *noopACLProvider) CheckACL(_ *fabric.SignedProposal) error {
	return nil
}
