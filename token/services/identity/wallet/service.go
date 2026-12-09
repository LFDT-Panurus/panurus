/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wallet

import (
	"context"

	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

var (
	// This makes sure that Service implements driver.WalletService
	_ tdriver.WalletService = &Service{}
)

var (
	// ErrNilRecipientData is returned when a nil RecipientData is passed to RegisterRecipientIdentity
	ErrNilRecipientData = errors.New("nil recipient data")
)

type RoleRegistries map[idriver.IdentityRoleType]RoleRegistry

// RoleRegistry models an external registry that holds wallets for a given role.
// It is used by the wallet service to lookup and register identities and wallets.
//
//go:generate counterfeiter -test -o fake_registry_test.go -fake-name RoleRegistry . RoleRegistry
type RoleRegistry interface {
	WalletIDs(ctx context.Context) ([]string, error)
	RegisterIdentity(ctx context.Context, config tdriver.IdentityConfiguration) error
	WalletByID(ctx context.Context, role idriver.IdentityRoleType, id tdriver.WalletLookupID) (tdriver.Wallet, error)
	// Done releases all the resources allocated by this service.
	Done() error
}

// Service implements the driver.WalletService interface.
// Service exposes wallet-related helper operations used by the token management layer.
// It delegates identity operations to the configured IdentityProvider and uses
// registries for role-specific wallet lookups and registrations.
type Service struct {
	Logger           logging.Logger
	IdentityProvider tdriver.IdentityProvider
	Deserializer     tdriver.Deserializer
	RoleRegistries   RoleRegistries
}

// NewService creates a new wallet Service.
func NewService(
	logger logging.Logger,
	identityProvider tdriver.IdentityProvider,
	deserializer tdriver.Deserializer,
	roleRegistries RoleRegistries,
) *Service {
	return &Service{
		Logger:           logger,
		IdentityProvider: identityProvider,
		Deserializer:     deserializer,
		RoleRegistries:   roleRegistries,
	}
}

// registry returns the RoleRegistry configured for the given role, or a descriptive
// error when none is configured. It replaces a bare map index whose nil result would
// otherwise turn a missing-role misconfiguration into a nil-interface method-call panic
// at first use.
//
//nolint:ireturn // RoleRegistry is the map's value type; callers legitimately need the interface
func (s *Service) registry(role idriver.IdentityRoleType) (RoleRegistry, error) {
	reg, ok := s.RoleRegistries[role]
	if !ok || utils.IsNil(reg) {
		// Warn, not just return: the biggest consumers (token/core/common/authorization.go)
		// treat any accessor error as "not my wallet" and degrade silently, so a mis-wired
		// role would otherwise leave no trace at all. See #2068.
		s.Logger.Warnf("no registry configured for %s role; wallet lookups for this role will fail", idriver.RoleToString(role))

		return nil, errors.Errorf("no registry configured for %s role", idriver.RoleToString(role))
	}

	return reg, nil
}

// roleWallet looks up the registry for the given role, fetches the wallet bound to id, and
// returns it as the concrete role-wallet interface W. Unlike a bare type assertion, a wallet
// that does not implement W yields a descriptive error instead of panicking the calling
// goroutine — the defect that #2068 addresses for a custom or partially-implemented
// WalletFactory/RoleRegistry.
func roleWallet[W tdriver.Wallet](ctx context.Context, s *Service, role idriver.IdentityRoleType, id tdriver.WalletLookupID) (W, error) {
	var zero W
	reg, err := s.registry(role)
	if err != nil {
		return zero, err
	}
	w, err := reg.WalletByID(ctx, role, id)
	if err != nil {
		return zero, err
	}
	if w == nil {
		// A registry returning (nil, nil): report it as a nil wallet rather than letting it
		// fall through to the assertion below, whose "[<nil>] does not implement" message
		// would read as a type mismatch when the wallet is simply absent.
		s.Logger.WarnfContext(ctx, "registry for %s role returned a nil wallet for lookup [%v]", idriver.RoleToString(role), id)

		return zero, errors.Errorf("registry for %s role returned a nil wallet for lookup [%v]", idriver.RoleToString(role), id)
	}
	rw, ok := w.(W)
	if !ok {
		// Report the concrete type with %T rather than calling w.ID(): a RoleRegistry
		// may hand back a typed-nil wallet (non-nil interface, nil pointer) that fails
		// this assertion, and w.ID() would then panic on the nil receiver — inside the
		// very path whose purpose is to turn that panic into a typed error.
		s.Logger.WarnfContext(ctx, "registry for %s role returned a wallet [%T] not implementing the expected interface for lookup [%v]", idriver.RoleToString(role), w, id)

		return zero, errors.Errorf("wallet [%T] for %s role lookup [%v] does not implement the expected wallet interface", w, idriver.RoleToString(role), id)
	}
	// The assertion above succeeds for a typed-nil wallet whose concrete type *does*
	// satisfy W (e.g. a nil *role.OwnerWallet for OwnerRole: role.Registry stores it
	// verbatim and WalletByID's cache fast-path returns it because the interface is
	// non-nil). rw would then be a non-nil interface wrapping a nil pointer, and the
	// caller's first method call (e.g. wallet.ID() in authorization.IsMine) panics —
	// the exact defect #2068 is about. Guard it the same way as a missing registry.
	if utils.IsNil(rw) {
		s.Logger.WarnfContext(ctx, "registry for %s role returned a nil wallet for lookup [%v]", idriver.RoleToString(role), id)

		return zero, errors.Errorf("registry for %s role returned a nil wallet for lookup [%v]", idriver.RoleToString(role), id)
	}

	return rw, nil
}

// RegisterOwnerIdentity registers a long-term owner identity using the owner registry.
func (s *Service) RegisterOwnerIdentity(ctx context.Context, config tdriver.IdentityConfiguration) error {
	reg, err := s.registry(idriver.OwnerRole)
	if err != nil {
		return err
	}

	return reg.RegisterIdentity(ctx, config)
}

// RegisterIssuerIdentity registers a long-term issuer identity using the issuer registry.
func (s *Service) RegisterIssuerIdentity(ctx context.Context, config tdriver.IdentityConfiguration) error {
	reg, err := s.registry(idriver.IssuerRole)
	if err != nil {
		return err
	}

	return reg.RegisterIdentity(ctx, config)
}

// GetAuditInfo retrieves audit information for the given identity using the configured IdentityProvider.
func (s *Service) GetAuditInfo(ctx context.Context, id tdriver.Identity) ([]byte, error) {
	return s.IdentityProvider.GetAuditInfo(ctx, id)
}

// GetEnrollmentID extracts the enrollment id from the passed audit information using the IdentityProvider.
func (s *Service) GetEnrollmentID(ctx context.Context, identity tdriver.Identity, auditInfo []byte) (string, error) {
	return s.IdentityProvider.GetEnrollmentID(ctx, identity, auditInfo)
}

// GetRevocationHandle extracts the revocation handle from the passed audit information using the IdentityProvider.
func (s *Service) GetRevocationHandle(ctx context.Context, identity tdriver.Identity, auditInfo []byte) (string, error) {
	return s.IdentityProvider.GetRevocationHandler(ctx, identity, auditInfo)
}

// GetEIDAndRH returns both enrollment ID and revocation handle from audit info via the IdentityProvider.
func (s *Service) GetEIDAndRH(ctx context.Context, identity tdriver.Identity, auditInfo []byte) (string, string, error) {
	return s.IdentityProvider.GetEIDAndRH(ctx, identity, auditInfo)
}

// RegisterRecipientIdentity registers the passed identity as a third-party recipient identity.
// The function performs these steps:
//   - validate the input
//   - reject an empty identity
//   - match the identity against the provided audit info using the Deserializer (before any provider registration)
//   - require the identity to deserialize into an owner verifier
//   - ask the IdentityProvider to register the recipient identity
//   - store the recipient data via the IdentityProvider
//
// If RegisterRecipientData fails after RegisterRecipientIdentity succeeds, the IdentityProvider
// may implement identity.RecipientRegistrationRollback so partial registration can be undone.
//
// Verification: the identity arrives from a remote party over the recipient
// exchange, so the two checks around the audit-info match are what stop a
// well-formed-looking but unusable identity from being recorded as a recipient.
// An empty identity is refused because identities are keyed by unique id and
// every empty identity shares one key. Requiring GetOwnerVerifier to succeed
// refuses an identity no verifier can ever be built for: such an identity
// cannot validate a signature, so tokens sent to it could never be spent, and
// the same call is what a validator performs on the owner of every transfer
// input. Both checks run against the same typed-identity deserializer
// multiplex that MatchIdentity already uses, so they accept exactly the
// identity types this driver supports.
// See docs/security/store_integrity_verification.md.
func (s *Service) RegisterRecipientIdentity(ctx context.Context, data *tdriver.RecipientData) error {
	// Validate basic structure: nil/empty checks and length bounds as a DoS guard.
	// This is the single nil guard for this entry point, so it must run before anything
	// dereferences data. Driver-specific validation (audit-info format, typed-identity
	// structure, enrollment ID / revocation handle) is intentionally not performed here:
	// it is technology-specific and belongs to the driver deserializers, which MatchIdentity
	// dispatches to below. How strong that downstream check is varies by driver — for idemix
	// it is a cryptographic proof, for x509 only an EID/CommonName consistency check over a
	// certificate that is chain-checked only when the public parameters carry x509 owner
	// roots — so it is not a proof of ownership for every driver. Call
	// sites that need one layer it on separately (see ttx.verifyRecipientAttestation).
	if err := validateBasicStructure(data); err != nil {
		return errors.Wrap(err, "basic structure validation failed")
	}
	if err := integrity.CheckIdentity(data.Identity); err != nil {
		return errors.WithMessage(err, "invalid recipient data")
	}

	s.Logger.DebugfContext(ctx, "register recipient identity [%s] with audit info [%s]", data.Identity, utils.Hashable(data.AuditInfo))

	// Match identity against audit info (cryptographic binding) before any registration.
	if err := s.Deserializer.MatchIdentity(ctx, data.Identity, data.AuditInfo); err != nil {
		return errors.Wrapf(err, "failed to match identity to audit information for [%s]:[%s]", data.Identity, utils.Hashable(data.AuditInfo))
	}
	if _, err := s.Deserializer.GetOwnerVerifier(ctx, data.Identity); err != nil {
		return errors.Wrapf(err, "failed to derive an owner verifier for recipient identity [%s]", data.Identity)
	}

	if err := s.IdentityProvider.RegisterRecipientIdentity(ctx, data.Identity); err != nil {
		return errors.Wrapf(err, "failed to register recipient identity")
	}

	if err := s.IdentityProvider.RegisterRecipientData(ctx, data); err != nil {
		if rb, ok := s.IdentityProvider.(identity.RecipientRegistrationRollback); ok {
			rb.RollbackPartialRecipientRegistration(ctx, data.Identity)
		}

		return errors.Wrapf(err, "failed registering audit info for owner [%s]", data.Identity)
	}

	return nil
}

// Wallet returns a wallet bound to the passed identity. It tries to resolve an owner wallet first
// and then an issuer wallet. It returns nil if no wallet is found.
func (s *Service) Wallet(ctx context.Context, identity tdriver.Identity) tdriver.Wallet {
	w, err := s.OwnerWallet(ctx, identity)
	if err != nil {
		s.Logger.DebugfContext(ctx, "no owner wallet for identity [%s]: %v", identity, err)
	} else if w != nil {
		return w
	}
	iw, err := s.IssuerWallet(ctx, identity)
	if err != nil {
		s.Logger.DebugfContext(ctx, "no issuer wallet for identity [%s]: %v", identity, err)
	} else if iw != nil {
		return iw
	}

	return nil
}

// OwnerWalletIDs returns the list of owner wallet identifiers from the owner registry.
func (s *Service) OwnerWalletIDs(ctx context.Context) ([]string, error) {
	reg, err := s.registry(idriver.OwnerRole)
	if err != nil {
		return nil, err
	}

	return reg.WalletIDs(ctx)
}

// OwnerWallet returns the OwnerWallet instance bound to the passed lookup id.
// It returns an error (rather than panicking) if no owner registry is configured or the
// resolved wallet does not implement tdriver.OwnerWallet.
func (s *Service) OwnerWallet(ctx context.Context, id tdriver.WalletLookupID) (tdriver.OwnerWallet, error) {
	return roleWallet[tdriver.OwnerWallet](ctx, s, idriver.OwnerRole, id)
}

// IssuerWallet returns the IssuerWallet instance bound to the passed lookup id.
// It returns an error (rather than panicking) if no issuer registry is configured or the
// resolved wallet does not implement tdriver.IssuerWallet.
func (s *Service) IssuerWallet(ctx context.Context, id tdriver.WalletLookupID) (tdriver.IssuerWallet, error) {
	return roleWallet[tdriver.IssuerWallet](ctx, s, idriver.IssuerRole, id)
}

// AuditorWallet returns the AuditorWallet instance bound to the passed lookup id.
// It returns an error (rather than panicking) if no auditor registry is configured or the
// resolved wallet does not implement tdriver.AuditorWallet.
func (s *Service) AuditorWallet(ctx context.Context, id tdriver.WalletLookupID) (tdriver.AuditorWallet, error) {
	return roleWallet[tdriver.AuditorWallet](ctx, s, idriver.AuditorRole, id)
}

// CertifierWallet returns the CertifierWallet instance bound to the passed lookup id.
// It returns an error (rather than panicking) if no certifier registry is configured or the
// resolved wallet does not implement tdriver.CertifierWallet.
func (s *Service) CertifierWallet(ctx context.Context, id tdriver.WalletLookupID) (tdriver.CertifierWallet, error) {
	return roleWallet[tdriver.CertifierWallet](ctx, s, idriver.CertifierRole, id)
}

// SpendIDs returns the spend ids for the passed token ids.
// The current implementation converts token.ID into its string representation.
func (s *Service) SpendIDs(ids ...*token.ID) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	res := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == nil {
			// skip nil ids
			continue
		}
		res = append(res, id.String())
	}

	return res, nil
}

// Done releases all the resources allocated by this service.
func (s *Service) Done() error {
	var err error
	for role, reg := range s.RoleRegistries {
		if utils.IsNil(reg) {
			// Shutdown is the last chance to notice a mis-wired role; surface it at least
			// once rather than skipping in silence.
			s.Logger.Warnf("skipping Done() for %s role: no usable registry configured", idriver.RoleToString(role))

			continue
		}
		err = errors.Join(err, reg.Done())
	}

	return err
}

// Convert converts a map of concrete registries into a map of the RoleRegistry interface type.
func Convert[T RoleRegistry](s map[idriver.IdentityRoleType]T) RoleRegistries {
	res := make(RoleRegistries, len(s))
	for role, v := range s {
		res[role] = v
	}

	return res
}
