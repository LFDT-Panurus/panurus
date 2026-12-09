/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package dep

import (
	"context"
	"reflect"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/db"
	"github.com/LFDT-Panurus/panurus/token"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	cdriver "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

var (
	networkProviderType         = reflect.TypeFor[*NetworkProvider]()
	tmsProviderType             = reflect.TypeFor[*TokenManagementServiceProvider]()
	networkIdentityProviderType = reflect.TypeFor[*NetworkIdentityProvider]()
	transactionDBProviderType   = reflect.TypeFor[*TransactionDBProvider]()
	auditDBProviderType         = reflect.TypeFor[*AuditDBProvider]()
	resourceLimitsProviderType  = reflect.TypeFor[*utils.ResourceLimitsProvider]()
)

// GetResourceLimitsProvider retrieves the node's utils.ResourceLimitsProvider from the given ServiceProvider.
func GetResourceLimitsProvider(sp token.ServiceProvider) (utils.ResourceLimitsProvider, error) {
	if sp == nil {
		return nil, errors.New("service provider cannot be nil")
	}
	s, err := sp.GetService(resourceLimitsProviderType)
	if err != nil {
		return nil, err
	}
	p, ok := s.(utils.ResourceLimitsProvider)
	if !ok {
		return nil, errors.Errorf("unexpected service type [%T] for resource limits provider", s)
	}

	return p, nil
}

// Network defines the subset of function of the network service needed by the ttx service.
//
//go:generate counterfeiter -o mock/network.go -fake-name Network . Network
type Network interface {
	AddFinalityListener(namespace string, txID string, listener network.FinalityListener) error
	GetTransactionStatus(ctx context.Context, namespace, txID string) (status int, tokenRequestHash []byte, message string, err error)
	NewEnvelope() *network.Envelope
	AnonymousIdentity() (view.Identity, error)
	LocalMembership() *network.LocalMembership
	ComputeTxID(n *network.TxID) string
}

// NetworkProvider gives access to instances of the Network interface.
//
//go:generate counterfeiter -o mock/network_provider.go -fake-name NetworkProvider . NetworkProvider
type NetworkProvider interface {
	// GetNetwork returns the Network instance for the given network and channel identifiers.
	GetNetwork(network string, channel string) (Network, error)
}

// GetNetworkProvider retrieves the NetworkProvider from the given ServiceProvider.
func GetNetworkProvider(sp token.ServiceProvider) (NetworkProvider, error) {
	if sp == nil {
		return nil, errors.New("service provider cannot be nil")
	}
	s, err := sp.GetService(networkProviderType)
	if err != nil {
		return nil, err
	}
	p, ok := s.(NetworkProvider)
	if !ok {
		return nil, errors.Errorf("unexpected service type [%T] for network provider", s)
	}

	return p, nil
}

// SignatureService defines the subset of function of the signature service needed by the ttx service.
type SignatureService interface {
	// IsMe checks if the given party is a local party meaning that a signer is bound to that identity.
	// A non-nil error means ownership could not be determined and the boolean must be ignored.
	IsMe(ctx context.Context, party token.Identity) (bool, error)
}

// TokenManagementService defines the interface of a token management service needed by ttx service.
//
//go:generate counterfeiter -o mock/tms.go -fake-name TokenManagementService . TokenManagementService
type TokenManagementService interface {
	ID() token.TMSID
	Network() string
	Channel() string
	NewRequest(anchor token.RequestAnchor) (*token.Request, error)
	SelectorManager() (token.SelectorManager, error)
	PublicParametersManager() *token.PublicParametersManager
	SigService() *token.SignatureService
	WalletManager() *token.WalletManager
	NewFullRequestFromBytes(raw []byte) (*token.Request, error)
	Vault() *token.Vault
}

// TokenManagementServiceWithExtensions extends TokenManagementService with additional functions needed by ttx service.
//
//go:generate counterfeiter -o mock/tmse.go -fake-name TokenManagementServiceWithExtensions . TokenManagementServiceWithExtensions
type TokenManagementServiceWithExtensions interface {
	TokenManagementService
	SetTokenManagementService(req *token.Request) error
}

// TokenManagementServiceProvider provides instances of TokenManagementServiceWithExtensions.
//
//go:generate counterfeiter -o mock/tmsp.go -fake-name TokenManagementServiceProvider . TokenManagementServiceProvider
type TokenManagementServiceProvider interface {
	// TokenManagementService returns the TokenManagementServiceWithExtensions instance for the given options.
	TokenManagementService(opts ...token.ServiceOption) (TokenManagementServiceWithExtensions, error)
}

// GetManagementService retrieves the TokenManagementServiceWithExtensions from the given ServiceProvider.
func GetManagementService(sp token.ServiceProvider, opts ...token.ServiceOption) (TokenManagementServiceWithExtensions, error) {
	if sp == nil {
		return nil, errors.New("service provider cannot be nil")
	}
	s, err := sp.GetService(tmsProviderType)
	if err != nil {
		return nil, err
	}
	tmsProvider, ok := s.(TokenManagementServiceProvider)
	if !ok {
		return nil, errors.Errorf("unexpected service type [%T] for token management service provider", s)
	}

	return tmsProvider.TokenManagementService(opts...)
}

// NetworkIdentitySigner is an alias for the FSC's Signer interface
//
//go:generate counterfeiter -o mock/nis.go -fake-name NetworkIdentitySigner . NetworkIdentitySigner
type NetworkIdentitySigner = cdriver.Signer

// NetworkIdentityProvider defines the subset of function of the network identity provider needed by the ttx service.
//
//go:generate counterfeiter -o mock/nip.go -fake-name NetworkIdentityProvider . NetworkIdentityProvider
type NetworkIdentityProvider interface {
	DefaultIdentity() view.Identity
	GetSigner(identity view.Identity) (NetworkIdentitySigner, error)
}

// GetNetworkIdentityProvider retrieves the NetworkIdentityProvider from the given ServiceProvider.
func GetNetworkIdentityProvider(sp token.ServiceProvider) (NetworkIdentityProvider, error) {
	if sp == nil {
		return nil, errors.New("service provider cannot be nil")
	}
	s, err := sp.GetService(networkIdentityProviderType)
	if err != nil {
		return nil, err
	}
	nip, ok := s.(NetworkIdentityProvider)
	if !ok {
		return nil, errors.Errorf("unexpected service type [%T] for network identity provider", s)
	}

	return nip, nil
}

// TransactionDB defines the subset of function of the transaction db needed by the ttx service.
// Both the owner transaction store (TransactionDBProvider) and the audit store
// (AuditDBProvider) are served through it; the two dependency-injection bindings are
// the provider types, which stay distinct.
//
//go:generate counterfeiter -o mock/transaction_db.go -fake-name TransactionDB . TransactionDB
type TransactionDB interface {
	GetStatus(ctx context.Context, txID string) (tdriver.TxStatus, error)
	GetStatuses(ctx context.Context, txIDs []string) (map[string]tdriver.TxStatus, error)
	AddStatusListener(txID string, ch chan db.TransactionStatusEvent)
	DeleteStatusListener(txID string, ch chan db.TransactionStatusEvent)
	ListenerTxIDs() []string
	NotifyStatus(ctx context.Context, txID string, status tdriver.TxStatus, message string)
}

// TransactionDBProvider is used to retrieve instances of TransactionDB.
//
//go:generate counterfeiter -o mock/transaction_db_provider.go -fake-name TransactionDBProvider . TransactionDBProvider
type TransactionDBProvider interface {
	// TransactionDB returns the TransactionDB for the given tms id
	TransactionDB(tmsID token.TMSID) (TransactionDB, error)
}

// GetTransactionDB returns the TransactionDB for the given tms ID.
func GetTransactionDB(sp token.ServiceProvider, tmsID token.TMSID) (TransactionDB, error) {
	if sp == nil {
		return nil, errors.New("service provider cannot be nil")
	}
	s, err := sp.GetService(transactionDBProviderType)
	if err != nil {
		return nil, err
	}
	provider, ok := s.(TransactionDBProvider)
	if !ok {
		return nil, errors.Errorf("unexpected service type [%T] for transaction db provider", s)
	}

	return provider.TransactionDB(tmsID)
}

// AuditDBProvider is used to retrieve the audit store, as a TransactionDB.
//
//go:generate counterfeiter -o mock/audit_db_provider.go -fake-name AuditDBProvider . AuditDBProvider
type AuditDBProvider interface {
	// AuditDB returns the audit store for the given tms id
	AuditDB(tmsID token.TMSID) (TransactionDB, error)
}

// GetAuditDB returns the audit store for the given tms ID.
func GetAuditDB(sp token.ServiceProvider, tmsID token.TMSID) (TransactionDB, error) {
	if sp == nil {
		return nil, errors.New("service provider cannot be nil")
	}
	s, err := sp.GetService(auditDBProviderType)
	if err != nil {
		return nil, err
	}
	provider, ok := s.(AuditDBProvider)
	if !ok {
		return nil, errors.Errorf("unexpected service type [%T] for audit db provider", s)
	}

	return provider.AuditDB(tmsID)
}
