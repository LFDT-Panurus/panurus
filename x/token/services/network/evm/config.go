/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

import (
	"math"
	"math/big"
	"strings"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/endorsement"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// Configuration defaults. They are applied at load time so a minimal config (endpoint, chain id,
// contracts, endorsement) is enough to run, and every unset knob has a documented, safe value.
const (
	// defaultBlockTag is the block tag state reads use: the PoS finalized tag, which removes reorg
	// handling from v1. It aliases the canonical value in the client package.
	defaultBlockTag = client.BlockTagFinalized
	// defaultPollInterval is how often finality polls a transaction's status.
	defaultPollInterval = 2 * time.Second
	// defaultFinalityTimeout bounds how long a transaction is awaited before it is treated as failed.
	// It carries real margin over minFinalizedTagTimeout so a deployment running
	// on defaults alone is not sitting at the edge of normal PoS finalization variance.
	defaultFinalityTimeout = 20 * time.Minute
	// minFinalizedTagTimeout is the floor Validate enforces on Finality.Timeout when BlockTag is
	// finalized. Real time-to-finality on a PoS chain is ~13 minutes; a shorter timeout
	// cannot ever see a transaction finalize and condemns it regardless of whether it succeeded. It bounds
	// only the chain's own lag; a deployment that also delays broadcasting a signed transaction needs
	// additional headroom on top of this, which Validate has no way to know and cannot enforce.
	minFinalizedTagTimeout = 13 * time.Minute
	// defaultConflictGrace is how long a transaction whose inputs are already spent on chain is left
	// alone before it is condemned. See FinalityConfig.ConflictGrace for why it is not zero.
	defaultConflictGrace = 30 * time.Second
	// defaultGasMultiplier scales the node's gas estimate to absorb small state changes between
	// estimation and execution.
	defaultGasMultiplier = 1.2
	// defaultGasStrategy estimates gas per transaction rather than using a fixed limit.
	defaultGasStrategy = gasStrategyEstimate
)

// Gas strategies.
const (
	// gasStrategyEstimate asks the node to estimate gas and scales it by Multiplier.
	gasStrategyEstimate = "estimate"
	// gasStrategyFixed uses Limit for every transaction.
	gasStrategyFixed = "fixed"
)

// Config is the EVM network configuration for one TMS, read from
// token.tms.<tms-id>.services.network.evm.
type Config struct {
	// Endpoint is the node's JSON-RPC URL.
	Endpoint string `yaml:"endpoint"`
	// ChainID is the chain the driver signs for; it is checked against the node at startup so a
	// misconfiguration surfaces immediately rather than as rejected transactions.
	ChainID int64 `yaml:"chainID"`

	Contracts   ContractsConfig   `yaml:"contracts"`
	Finality    FinalityConfig    `yaml:"finality"`
	Gas         GasConfig         `yaml:"gas"`
	Endorser    EndorserConfig    `yaml:"endorser"`
	Submitter   SubmitterConfig   `yaml:"submitter"`
	Endorsement EndorsementConfig `yaml:"endorsement"`
}

// ContractsConfig holds the deployed contract addresses for the TMS.
type ContractsConfig struct {
	// TokenState is this TMS's TokenState clone; it also anchors the EIP-712 domain.
	TokenState string `yaml:"tokenState"`
	// EndorsementVerifier is the verifier the TokenState calls; optional in config, since the
	// TokenState holds the authoritative reference.
	EndorsementVerifier string `yaml:"endorsementVerifier"`
}

// FinalityConfig controls how transaction finality is observed.
type FinalityConfig struct {
	// BlockTag is the tag state is read at: finalized (default, no reorg risk), safe, or latest (no
	// reorg protection at all; only appropriate for a local, instant-mining chain).
	BlockTag string `yaml:"blockTag"`
	// PollInterval is the delay between status polls.
	PollInterval time.Duration `yaml:"pollInterval"`
	// Timeout bounds how long a finality listener waits for the anchor. It is not a failure signal: a
	// failed apply reverts and emits no log, so an anchor missing at the timeout may still land, and
	// the listener gets an error rather than Invalid.
	Timeout time.Duration `yaml:"timeout"`
	// ConflictGrace is how long recovery waits, after it first observes that a transaction's inputs
	// have already been spent by someone else, before recording it as invalid. Absence plus a spent
	// input is proof the transaction can never apply, so this is not a confidence interval - it is a
	// deliberate delay, and it is needed twice over:
	//
	//   - The evidence appears the moment the *competing* transaction lands, which can be well before
	//     this one is broadcast. A transaction prepared, held, and broadcast later is indistinguishable
	//     from one already rejected, so condemning on sight would delete transfers still on their way.
	//     The shared fungible bodies do exactly this: they prepare two conflicting transfers, land the
	//     first, and then assert the second is *still* pending (integration/token/fungible/tests.go,
	//     the alice -55 / bob 110 holding checks) before broadcasting it.
	//   - Bounded from above by the same suite: the holding a rejected transfer reserved has to be
	//     released inside a 30-second Eventually a few lines later, so the verdict cannot be deferred
	//     much past this either.
	//
	// Thirty seconds sits in that window with margin on both sides. Like every other duration in this
	// struct, an unset or non-positive value defaults rather than disabling the behaviour it controls.
	// A value above Timeout is not rejected - Timeout can legitimately be edited after load without
	// this being re-derived - but the consumer of this field clamps the value it actually waits to
	// min(ConflictGrace, Timeout).
	ConflictGrace time.Duration `yaml:"conflictGrace"`
	// FromBlock is where log searches start when resolving an anchor to its transaction hash. It
	// defaults to zero, the whole chain, which is right for a freshly bootstrapped network; on a chain
	// where the TokenState was deployed much later, set it to the deployment block so the search does
	// not walk history that cannot contain the event.
	FromBlock uint64 `yaml:"fromBlock"`
}

// GasConfig controls gas limit selection and fee safety caps.
type GasConfig struct {
	// Strategy is estimate or fixed.
	Strategy string `yaml:"strategy"`
	// Multiplier scales the node's estimate when Strategy is estimate.
	Multiplier float64 `yaml:"multiplier"`
	// Limit is the gas limit used when Strategy is fixed.
	Limit uint64 `yaml:"limit"`
	// MaxGasLimit, when non-zero, caps the gas limit the submitter will sign for any single
	// transaction, protecting against an inflated estimate from a misbehaving RPC node.
	MaxGasLimit uint64 `yaml:"maxGasLimit"`
	// MaxFeePerGasCap, when non-empty (wei, decimal or 0x-prefixed hex), caps the EIP-1559
	// maxFeePerGas the submitter will sign, preventing an RPC node from draining the submitter
	// account with an inflated fee suggestion.
	MaxFeePerGasCap string `yaml:"maxFeePerGasCap"`
	// MaxPriorityFeePerGasCap, when non-empty (wei, decimal or 0x-prefixed hex), caps the EIP-1559
	// maxPriorityFeePerGas the submitter will sign.
	MaxPriorityFeePerGasCap string `yaml:"maxPriorityFeePerGasCap"`
}

// EndorserConfig describes this node's endorser identity, present only if the node endorses.
type EndorserConfig struct {
	// Enabled marks this node as an endorser.
	Enabled bool `yaml:"enabled"`
	// Keystore is the path to this endorser's secp256k1 key material.
	Keystore string `yaml:"keystore"`
	// Address is the endorser's Ethereum address, as registered in the EndorsementVerifier.
	Address string `yaml:"address"`
	// FSCIdentity is the endorser's FSC identity, used to route endorsement requests.
	FSCIdentity string `yaml:"fscIdentity"`
}

// SubmitterConfig describes the account that signs and pays for transactions.
type SubmitterConfig struct {
	// Keystore is the path to the submitter's secp256k1 key material.
	Keystore string `yaml:"keystore"`
	// Address is the submitter's Ethereum address.
	Address string `yaml:"address"`
}

// EndorsementConfig is the endorsement policy: the quorum, who may ask for endorsement, and the
// endorser set with the address to FSC identity binding the initiator routes on.
type EndorsementConfig struct {
	// Threshold is the number of distinct endorser signatures a transaction needs. It must match the
	// threshold the EndorsementVerifier was constructed with.
	Threshold uint `yaml:"threshold"`
	// Allowlist is the FSC identities permitted to request ordinary token endorsements
	// (KindApproval). It is fail-closed: when this node is configured to endorse, an empty allowlist
	// is a validation error rather than a default that resolves to anyone. There is no automatic "the
	// TMS network's nodes" fallback; every permitted requester has to be named.
	Allowlist []string `yaml:"allowlist"`
	// SetupAllowlist is the separate, fail-closed list of FSC identities permitted to request
	// public-parameters updates (KindSetup). When empty, this node refuses all KindSetup requests;
	// it never falls back to Allowlist.
	SetupAllowlist []string `yaml:"setupAllowlist"`
	// Endorsers binds each endorser's Ethereum address to its FSC identity.
	Endorsers []EndorserBinding `yaml:"endorsers"`
}

// EndorserBinding is one endorser's address and FSC identity.
type EndorserBinding struct {
	Address     string `yaml:"address"`
	FSCIdentity string `yaml:"fscIdentity"`
}

// LoadConfig reads the EVM configuration from the TMS configuration, applies defaults, and validates
// it. It fails fast: a bad configuration is a startup error, never a surprise at the
// first transaction.
func LoadConfig(configuration Configuration) (*Config, error) {
	var c Config
	if err := configuration.UnmarshalKey(EVMConfigKey, &c); err != nil {
		return nil, errors.Wrapf(err, "failed to unmarshal evm configuration under [%s]", EVMConfigKey)
	}
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &c, nil
}

// Configuration is the slice of the SDK's configuration service this package needs.
type Configuration interface {
	// IsSet reports whether a key is defined.
	IsSet(key string) bool
	// UnmarshalKey decodes the value at key into rawVal.
	UnmarshalKey(key string, rawVal any) error
}

// applyDefaults fills unset optional fields.
func (c *Config) applyDefaults() {
	if c.Finality.BlockTag == "" {
		c.Finality.BlockTag = defaultBlockTag
	}
	if c.Finality.PollInterval <= 0 {
		c.Finality.PollInterval = defaultPollInterval
	}
	if c.Finality.Timeout <= 0 {
		c.Finality.Timeout = defaultFinalityTimeout
	}
	if c.Finality.ConflictGrace <= 0 {
		// Clamped to Timeout: a deployment or test that configures a short timeout (there are several
		// well under 30s) gets a grace no longer than that timeout, rather than a default that Validate
		// would then have to reject.
		c.Finality.ConflictGrace = min(defaultConflictGrace, c.Finality.Timeout)
	}
	if c.Gas.Strategy == "" {
		c.Gas.Strategy = defaultGasStrategy
	}
	if c.Gas.Multiplier <= 0 {
		c.Gas.Multiplier = defaultGasMultiplier
	}
}

// Validate checks the configuration is internally consistent and usable.
func (c *Config) Validate() error {
	if c.Endpoint == "" {
		return errors.New("evm config: endpoint is required")
	}
	if c.ChainID <= 0 {
		return errors.Errorf("evm config: chainID must be positive, got %d", c.ChainID)
	}
	if _, err := c.TokenStateAddress(); err != nil {
		return err
	}
	if c.Contracts.EndorsementVerifier != "" {
		if _, err := client.HexToAddress(c.Contracts.EndorsementVerifier); err != nil {
			return errors.Wrap(err, "evm config: invalid endorsementVerifier address")
		}
	}
	switch c.Finality.BlockTag {
	case client.BlockTagFinalized, client.BlockTagSafe, client.BlockTagLatest:
	default:
		return errors.Errorf("evm config: unsupported finality blockTag [%s]", c.Finality.BlockTag)
	}
	if c.Finality.BlockTag == client.BlockTagFinalized && c.Finality.Timeout < minFinalizedTagTimeout {
		return errors.Errorf(
			"evm config: finality.timeout [%s] is shorter than the finalized tag's own time-to-finality "+
				"(~%s); it would condemn every transaction regardless of whether it succeeded",
			c.Finality.Timeout, minFinalizedTagTimeout,
		)
	}
	if c.Finality.PollInterval >= c.Finality.Timeout {
		// A watch never polls before its first tick, so a poll interval at or above the timeout means
		// the timeout always fires first: the watch times out without ever reading the chain, and a
		// transaction that is already final gets reported as unreachable instead.
		return errors.Errorf(
			"evm config: finality.pollInterval [%s] must be shorter than finality.timeout [%s]; "+
				"otherwise the watch never gets a chance to poll before the timeout fires",
			c.Finality.PollInterval, c.Finality.Timeout,
		)
	}
	if err := c.validateGas(); err != nil {
		return err
	}

	return c.validateEndorsement()
}

func (c *Config) validateGas() error {
	switch c.Gas.Strategy {
	case gasStrategyEstimate:
		if math.IsNaN(c.Gas.Multiplier) || math.IsInf(c.Gas.Multiplier, 0) || c.Gas.Multiplier < 1 {
			return errors.Errorf("evm config: gas multiplier must be a finite number at least 1, got %v", c.Gas.Multiplier)
		}
	case gasStrategyFixed:
		if c.Gas.Limit == 0 {
			return errors.New("evm config: gas limit is required when strategy is fixed")
		}
		if c.Gas.MaxGasLimit != 0 && c.Gas.Limit > c.Gas.MaxGasLimit {
			return errors.Errorf("evm config: fixed gas limit %d exceeds maxGasLimit %d", c.Gas.Limit, c.Gas.MaxGasLimit)
		}
	default:
		return errors.Errorf("evm config: unsupported gas strategy [%s]", c.Gas.Strategy)
	}
	maxFeeCap, err := parseOptionalFeeCap("maxFeePerGasCap", c.Gas.MaxFeePerGasCap)
	if err != nil {
		return err
	}
	maxTipCap, err := parseOptionalFeeCap("maxPriorityFeePerGasCap", c.Gas.MaxPriorityFeePerGasCap)
	if err != nil {
		return err
	}
	if maxFeeCap != nil && maxTipCap != nil && maxTipCap.Cmp(maxFeeCap) > 0 {
		return errors.Errorf("evm config: gas.maxPriorityFeePerGasCap [%s] exceeds gas.maxFeePerGasCap [%s]",
			c.Gas.MaxPriorityFeePerGasCap, c.Gas.MaxFeePerGasCap)
	}

	return nil
}

// parseOptionalFeeCap parses an optional wei cap (decimal or 0x-prefixed hex), requiring a positive
// integer when set. Explicit base selection avoids accidental octal parsing of leading zeros.
func parseOptionalFeeCap(field, raw string) (*big.Int, error) {
	if raw == "" {
		return nil, nil
	}
	var (
		v  *big.Int
		ok bool
	)
	switch {
	case strings.HasPrefix(raw, "0x"), strings.HasPrefix(raw, "0X"):
		v, ok = new(big.Int).SetString(raw[2:], 16)
	default:
		v, ok = new(big.Int).SetString(raw, 10)
	}
	if !ok || v.Sign() <= 0 {
		return nil, errors.Errorf("evm config: gas.%s must be a positive integer, got [%s]", field, raw)
	}

	return v, nil
}

// validateEndorsement enforces the quorum invariants: a positive threshold no larger than the
// endorser set, and every endorser carrying both an address and an FSC identity (one without the
// other cannot be routed to or recovered from). Duplicate addresses are rejected because
// the contract counts distinct signers, so a duplicate would inflate an apparent quorum.
func (c *Config) validateEndorsement() error {
	e := c.Endorsement
	if len(e.Endorsers) == 0 {
		return errors.New("evm config: no endorsers configured")
	}
	if e.Threshold == 0 {
		return errors.New("evm config: endorsement threshold must be positive")
	}
	// Compared in uint space deliberately: converting e.Threshold to int would wrap a value above
	// math.MaxInt negative, and a negative "threshold" would then pass this bound check instead of
	// failing it.
	if e.Threshold > uint(len(e.Endorsers)) {
		return errors.Errorf("evm config: endorsement threshold %d exceeds the %d configured endorsers",
			e.Threshold, len(e.Endorsers))
	}

	seen := make(map[client.Address]struct{}, len(e.Endorsers))
	named := make(map[string]struct{}, len(e.Endorsers))
	for i, b := range e.Endorsers {
		if b.FSCIdentity == "" {
			return errors.Errorf("evm config: endorser %d has no fscIdentity", i)
		}
		addr, err := client.HexToAddress(b.Address)
		if err != nil {
			return errors.Wrapf(err, "evm config: endorser %d has an invalid address", i)
		}
		if _, dup := seen[addr]; dup {
			return errors.Errorf("evm config: duplicate endorser address [%s]", b.Address)
		}
		// A repeated fscIdentity inflates the apparent quorum the same way a repeated address does,
		// one level up. An endorser node signs with the one key it is configured with, so two bindings
		// naming it cannot yield two distinct signatures, and the contract counts distinct signers.
		// The set then looks larger than it is: a threshold the endorsers can never reach passes
		// validation here, matches the deployed verifier's address set, and fails at every
		// transaction instead of at startup.
		if _, dup := named[b.FSCIdentity]; dup {
			return errors.Errorf(
				"evm config: endorser identity [%s] is bound twice; one node cannot supply two of the "+
					"distinct signatures a quorum needs", b.FSCIdentity)
		}
		seen[addr] = struct{}{}
		named[b.FSCIdentity] = struct{}{}
	}

	if c.Endorser.Enabled {
		if c.Endorser.Address == "" {
			return errors.New("evm config: endorser.address is required when endorser.enabled is set")
		}
		selfAddr, err := client.HexToAddress(c.Endorser.Address)
		if err != nil {
			return errors.Wrap(err, "evm config: invalid endorser address")
		}
		// Without this, a node whose own address is missing from endorsement.endorsers, or typo'd
		// against the entry that was meant to name it, starts cleanly and signs endorsements the
		// initiator's registry does not recognise: Initiator.verify discards them as ErrUnknownSigner,
		// silently, with no startup error and only a debug log - the node looks like a healthy endorser
		// that simply never contributes to a quorum.
		if _, ok := seen[selfAddr]; !ok {
			return errors.Errorf(
				"evm config: endorser.address [%s] does not appear in endorsement.endorsers; "+
					"this node would sign endorsements no registry recognises", c.Endorser.Address)
		}
		// The authorizer is deliberately fail-closed: it refuses to build from an empty allowlist
		// rather than default to trusting everyone. Catching that here means a node left this way
		// fails at startup rather than coming up looking healthy and silently never registering as an
		// endorser, which is where this used to surface, as an error log easy to miss during wiring.
		if len(c.Endorsement.Allowlist) == 0 {
			return errors.New("evm config: endorsement.allowlist is required when endorser.enabled is set")
		}
	}

	return nil
}

// TokenStateAddress returns the configured TokenState clone address.
func (c *Config) TokenStateAddress() (client.Address, error) {
	if c.Contracts.TokenState == "" {
		return client.Address{}, errors.New("evm config: contracts.tokenState is required")
	}
	addr, err := client.HexToAddress(c.Contracts.TokenState)
	if err != nil {
		return client.Address{}, errors.Wrap(err, "evm config: invalid tokenState address")
	}

	return addr, nil
}

// IdentityResolver turns the node name a configuration carries into the FSC identity that node
// actually speaks with.
//
// The distinction matters twice over: a session is opened to an identity, not a name, so an
// unresolved name routes nowhere; and the allowlist is compared against the identity a session
// authenticated, so an unresolved name never matches and every request is refused as unauthorized.
type IdentityResolver func(name string) (view.Identity, error)

// EndorserRegistry builds the address to identity registry the endorsement flow routes on, from the
// configured endorser set. Names are resolved through the identity provider, the way
// the fabric endorsement service resolves its own.
func (c *Config) EndorserRegistry(resolve IdentityResolver) (*endorsement.Registry, error) {
	if resolve == nil {
		return nil, errors.New("evm config: no identity resolver for the endorser set")
	}
	endorsers := make([]endorsement.Endorser, 0, len(c.Endorsement.Endorsers))
	for i, b := range c.Endorsement.Endorsers {
		address, err := client.HexToAddress(b.Address)
		if err != nil {
			return nil, errors.Wrapf(err, "evm config: endorser %d has an invalid address", i)
		}
		identity, err := resolve(b.FSCIdentity)
		if err != nil {
			return nil, errors.Wrapf(err, "evm config: cannot resolve the identity of endorser [%s]", b.FSCIdentity)
		}
		if identity.IsNone() {
			return nil, errors.Errorf("evm config: endorser [%s] has no known identity", b.FSCIdentity)
		}
		endorsers = append(endorsers, endorsement.Endorser{Identity: identity, Address: address})
	}

	return endorsement.NewRegistry(endorsers)
}

// EndorserSigner validates this node's endorsement signing key at startup and returns a non-caching
// Signer that loads and zeroes the key on each Sign call, or nil when the node does not endorse.
func (c *Config) EndorserSigner() (*eip712.Signer, error) {
	if !c.Endorser.Enabled {
		return nil, nil
	}
	key, err := LoadKeyForAddress(c.Endorser.Keystore, c.Endorser.Address)
	if err != nil {
		return nil, err
	}
	address := eip712.PubKeyToAddress(key.PubKey())
	key.Zero()

	path, expected := c.Endorser.Keystore, address.Hex()

	return eip712.NewSignerFromLoader(address, func() (*secp256k1.PrivateKey, error) {
		return LoadKeyForAddress(path, expected)
	})
}

// AllowedSetupRequesters returns the identities permitted to request public-parameters updates
// (KindSetup). Returns nil when SetupAllowlist is empty (fail-closed: no setup requests admitted).
func (c *Config) AllowedSetupRequesters(resolve IdentityResolver) ([]view.Identity, error) {
	if len(c.Endorsement.SetupAllowlist) == 0 {
		return nil, nil
	}
	if resolve == nil {
		return nil, errors.New("evm config: no identity resolver for the setup allowlist")
	}
	out := make([]view.Identity, 0, len(c.Endorsement.SetupAllowlist))
	for _, name := range c.Endorsement.SetupAllowlist {
		identity, err := resolve(name)
		if err != nil || identity.IsNone() {
			logger.Warnf("allowlisted setup requester [%s] has no known identity here and will not be admitted", name)

			continue
		}
		out = append(out, identity)
	}

	return out, nil
}

// AllowedRequesters returns the identities permitted to request an endorsement. The allowlist is
// compared against the identity a session authenticated, so the configured names have to be resolved
// to identities or nothing ever matches.
func (c *Config) AllowedRequesters(resolve IdentityResolver) ([]view.Identity, error) {
	if resolve == nil {
		return nil, errors.New("evm config: no identity resolver for the allowlist")
	}
	out := make([]view.Identity, 0, len(c.Endorsement.Allowlist))
	for _, name := range c.Endorsement.Allowlist {
		// A name this node cannot resolve is dropped rather than fatal. It could never match an
		// authenticated caller anyway, and failing here would take the endorser down for every other
		// requester too. It is the common case, not the exotic one: the allowlist names every node in
		// the network, and a node does not resolve its own name.
		identity, err := resolve(name)
		if err != nil || identity.IsNone() {
			logger.Debugf("allowlisted requester [%s] has no known identity here and will not be admitted", name)

			continue
		}
		out = append(out, identity)
	}

	return out, nil
}

// ChainIDBig returns the chain id as a big.Int, the form the EIP-712 domain and transaction signing
// need.
func (c *Config) ChainIDBig() *big.Int { return big.NewInt(c.ChainID) }
