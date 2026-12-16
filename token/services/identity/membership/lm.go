/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package membership

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"sync"
	"unicode/utf8"

	"github.com/LFDT-Panurus/panurus/token"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/storage"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/collections/iterators"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/collections/sets"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"go.yaml.in/yaml/v3"
	"golang.org/x/sync/errgroup"
)

const (
	// MaxPriority is used to set a very high priority for identities that match
	// target identities. Smaller numeric values mean higher priority.
	MaxPriority = -1 // smaller numbers, higher priority
)

var logger = logging.MustGetLogger()

// IdentityConfiguration is an alias to the driver-level identity configuration
// structure. LocalMembership expects identity configuration data in this shape.
type IdentityConfiguration = tdriver.IdentityConfiguration

// Config models the part of idriver.Config that LocalMembership needs.
// It is used to translate configured filesystem paths into runtime paths.
//
//go:generate counterfeiter -o mock/config.go -fake-name Config . Config
type Config interface {
	// TranslatePath converts a configured path (may contain ~ or env vars)
	// into an absolute path usable by the runtime.
	TranslatePath(path string) string
	IdentitiesForRole(role idriver.IdentityRoleType) ([]idriver.ConfiguredIdentity, error)
}

// SignerDeserializerManager models the part of idriver.SignerDeserializerManager
// that LocalMembership interacts with. LocalMembership registers typed
// signer-deserializers for key managers so that signatures can be deserialized
// later on when processing tokens.
//
//go:generate counterfeiter -o mock/sdm.go -fake-name SignerDeserializerManager . SignerDeserializerManager
type SignerDeserializerManager interface {
	AddTypedSignerDeserializer(typ idriver.IdentityType, d idriver.TypedSignerDeserializer)
}

//go:generate counterfeiter -o mock/in.go -fake-name IdentityConfigurationNotifier . IdentityConfigurationNotifier
type IdentityConfigurationNotifier = idriver.IdentityConfigurationNotifier

//go:generate counterfeiter -o mock/ici.go -fake-name IdentityConfigurationIterator . IdentityConfigurationIterator
type IdentityConfigurationIterator = idriver.IdentityConfigurationIterator

// IdentityStoreService models the part of idriver.IdentityStoreService that
// LocalMembership needs. It provides a persistent place to record which
// identity configurations have been registered so they can be reloaded later.
//
//go:generate counterfeiter -o mock/iss.go -fake-name IdentityStoreService . IdentityStoreService
type IdentityStoreService interface {
	// AddConfiguration stores an identity configuration and the path to the
	// credentials relevant to this identity. The context may carry caller info.
	AddConfiguration(ctx context.Context, wp idriver.IdentityConfiguration) error
	// GetConfiguration returns the configuration with the given id and type.
	GetConfiguration(ctx context.Context, id, typ, url string) (*idriver.IdentityConfiguration, error)
	// GetConfigurationID returns the conf_id persisted for the configuration with the given
	// id, type and url, or the empty string if that configuration is not stored yet.
	GetConfigurationID(ctx context.Context, id, typ, url string) (string, error)
	// ConfigurationsByID returns all configurations with the given id and type, regardless of their url.
	ConfigurationsByID(ctx context.Context, id, configurationType string) ([]idriver.IdentityConfiguration, error)
	// ConfigurationExists returns true if a configuration with the given id,
	// type and URL already exists in the store.
	ConfigurationExists(ctx context.Context, id, typ, url string) (bool, error)
	// IteratorConfigurations returns an iterator over all configurations of
	// a given type stored in the persistent store.
	IteratorConfigurations(ctx context.Context, configurationType string) (IdentityConfigurationIterator, error)
	// Notifier returns an IdentityConfigurationNotifier for this store.
	Notifier() (idriver.IdentityConfigurationNotifier, error)
}

// IdentityProvider is an alias for the driver-level identity provider used to
// register identity descriptors, bind identities and resolve whether an
// identity belongs to this node (IsMe).
//
//go:generate counterfeiter -o mock/ip.go -fake-name IdentityProvider . IdentityProvider
type IdentityProvider interface {
	IsMe(context.Context, idriver.Identity) (bool, error)
	// Bind an ephemeral identity to another identity
	Bind(ctx context.Context, longTerm idriver.Identity, ephemeralIdentities ...idriver.Identity) error
	// RegisterIdentityDescriptor register the passed identity descriptor with an alias
	RegisterIdentityDescriptor(ctx context.Context, identityDescriptor *idriver.IdentityDescriptor, alias idriver.Identity) error
}

// KeyManagerProvider is responsible for producing a KeyManager for a given
// IdentityConfiguration. Multiple providers can be registered; the first one
// that succeeds is used for that identity.
// Get may be called concurrently for distinct configurations: Load resolves
// stored identity configurations in parallel. Each successfully returned
// KeyManager must either be independently owned by the caller or safe for
// concurrent EnrollmentID calls.
//
//go:generate counterfeiter -o mock/kmp.go -fake-name KeyManagerProvider . KeyManagerProvider
type KeyManagerProvider interface {
	Get(ctx context.Context, identityConfig *IdentityConfiguration) (KeyManager, error)
}

// KeyManager encapsulates operations over a key material source (local or
// remote). LocalMembership uses KeyManager to deserialize signers, obtain an
// enrollment ID, check whether the key manager is remote/anonymous, and to
// fetch the identity descriptor (Identity + AuditInfo) used for binding and
// registration.
//
//go:generate counterfeiter -o mock/km.go -fake-name KeyManager . KeyManager
type KeyManager interface {
	DeserializeVerifier(ctx context.Context, raw []byte) (tdriver.Verifier, error)
	DeserializeSigner(ctx context.Context, raw []byte) (tdriver.Signer, error)
	EnrollmentID() string
	IsRemote() bool
	Anonymous() bool
	IdentityType() idriver.IdentityType
	Identity(ctx context.Context, auditInfo []byte) (*idriver.IdentityDescriptor, error)
}

// LocalIdentityWithPriority pairs a loaded LocalIdentity with a priority
// value. Priorities are used when multiple identities share the same name to
// select which identity should be preferred.
type LocalIdentityWithPriority struct {
	Identity *LocalIdentity
	Priority int
}

// PriorityComparison compares two LocalIdentityWithPriority values. It gives
// precedence to smaller integer values (i.e. lower numeric value == higher
// priority).
var PriorityComparison = func(a, b LocalIdentityWithPriority) int {
	if a.Priority < b.Priority {
		return -1
	} else if a.Priority > b.Priority {
		return 1
	}

	return 0
}

// LocalMembership manages the set of long-term identities that this process
// can act as (or on behalf of). It supports loading identities from
// configuration files and from a persistent identity store, registering new
// identities, and looking up identity information used by the token
// processing stack.
//
// Concurrency: read/write access to the in-memory indices is guarded by
// `localIdentitiesMutex`.
//
// The main responsibilities are:
// - Load identities from configuration and persistent store
// - Register an identity configuration and persist it to the store
// - Provide IdentityInfo wrappers that fetch token.Identity instances on-demand
// - Maintain mappings by identity name and by concrete identity string
// - Register typed signer deserializers from the KeyManager with the global manager
type LocalMembership struct {
	logger                 logging.Logger
	config                 Config
	defaultNetworkIdentity token.Identity
	deserializerManager    SignerDeserializerManager
	identityDB             IdentityStoreService
	KeyManagerProviders    []KeyManagerProvider
	IdentityType           string
	IdentityProvider       IdentityProvider

	// signerRouter, when set, is populated with a confID->KeyManager entry for every local
	// identity loaded, so Provider.getSignerAndCache can dispatch to the pinned KeyManager
	// instead of scanning every KeyManager registered under the identity's type. Optional: nil
	// leaves deserializerManager-based dispatch as the only path, unchanged.
	signerRouter *identity.SignerRouter

	localIdentitiesMutex sync.RWMutex
	localIdentities      []*LocalIdentity
	// keyManagers holds every key manager loaded by this membership, so that Close can
	// release the ones that own resources. Guarded by localIdentitiesMutex.
	keyManagers               []KeyManager
	localIdentitiesByName     map[string][]LocalIdentityWithPriority
	localIdentitiesByIdentity map[string]*LocalIdentity
	localIdentitiesByConfig   map[string]*LocalIdentity
	targetIdentities          []token.Identity // optional list of identities to prefer
	anonymous                 bool             // when true, only anonymous identities are considered selectable by default
	closeOnce                 sync.Once
}

// SetSignerRouter sets the router that local identities self-register with as they are loaded.
// Must be called before Load for identities loaded during that call to be registered; identities
// loaded via refreshAndGet after this call are always registered.
func (l *LocalMembership) SetSignerRouter(router *identity.SignerRouter) {
	l.signerRouter = router
}

// NewLocalMembership creates a new LocalMembership instance.
// Parameters:
// - logger: logger scoped to the identity type
// - config: configuration provider used to translate paths
// - defaultNetworkIdentity: the root network identity to bind other identities to
// - deserializerManager: manager where typed signer deserializers are registered
// - identityDB: persistent store for identity configurations
// - identityType: the identity type string used to wrap loaded identities
// - defaultAnonymous: whether identities should be loaded as anonymous by default
// - identityProvider: provider used to register and bind identities
// - keyManagerProviders: list of key manager providers to try when loading an identity
func NewLocalMembership(
	logger logging.Logger,
	config Config,
	defaultNetworkIdentity token.Identity,
	deserializerManager SignerDeserializerManager,
	identityDB IdentityStoreService,
	identityType string,
	defaultAnonymous bool,
	identityProvider IdentityProvider,
	keyManagerProviders ...KeyManagerProvider,
) *LocalMembership {
	return &LocalMembership{
		logger:                    logger.Named(identityType),
		config:                    config,
		defaultNetworkIdentity:    defaultNetworkIdentity,
		deserializerManager:       deserializerManager,
		identityDB:                identityDB,
		localIdentitiesByName:     map[string][]LocalIdentityWithPriority{},
		localIdentitiesByIdentity: map[string]*LocalIdentity{},
		localIdentitiesByConfig:   map[string]*LocalIdentity{},
		IdentityType:              identityType,
		KeyManagerProviders:       keyManagerProviders,
		anonymous:                 defaultAnonymous,
		IdentityProvider:          identityProvider,
	}
}

// DefaultNetworkIdentity returns the root network identity used when binding loaded identities.
func (l *LocalMembership) DefaultNetworkIdentity() token.Identity {
	return l.defaultNetworkIdentity
}

// closer is implemented by key managers that hold resources needing an explicit
// release, such as the background identity provisioning of an idemix identity cache.
// It is declared here, on the consumer side, rather than widening KeyManager: most key
// managers own nothing that needs releasing.
type closer interface {
	Close()
}

// Close releases the resources held by this local membership: the key managers it
// loaded and the background identity notifier.
func (l *LocalMembership) Close() {
	l.closeOnce.Do(func() {
		// Release the key managers first. The notifier teardown below can return early
		// or fail, and stopping their background goroutines must not depend on it.
		l.localIdentitiesMutex.Lock()
		keyManagers := l.keyManagers
		l.keyManagers = nil
		confIDs := l.routedConfIDs()
		l.localIdentitiesMutex.Unlock()
		for _, keyManager := range keyManagers {
			if c, ok := keyManager.(closer); ok {
				c.Close()
			}
		}
		// Drop the routes to the key managers just closed: byConfID otherwise keeps them
		// reachable - and alive - for the lifetime of the router, and Resolve would hand out
		// signers from a closed key manager with the cryptographic probe skipped.
		if l.signerRouter != nil {
			l.signerRouter.Unregister(confIDs...)
		}

		notifier, err := l.identityDB.Notifier()
		if err != nil {
			if !errors.Is(err, storage.ErrNotSupported) {
				logger.Errorf("failed to get identity notifier: [%s]", err)
			}
			// no notifier, nothing to close
			return
		}
		if err := notifier.UnsubscribeAll(); err != nil {
			logger.Errorf("failed to unsubscribe [%s]: [%s]", l.IdentityType, err)
		}
	})
}

// routedConfIDs returns the conf_ids this membership registered with the signer router, or nil
// if no router is set. conf_id is derived from (ID, Type, URL) with Type being this membership's
// IdentityType, so these are only ever this membership's own entries - closing one role's
// membership cannot unpin another's. The caller must hold localIdentitiesMutex.
func (l *LocalMembership) routedConfIDs() []string {
	if l.signerRouter == nil {
		return nil
	}
	confIDs := make([]string, 0, len(l.localIdentities))
	for _, li := range l.localIdentities {
		if len(li.ConfigurationID) != 0 {
			confIDs = append(confIDs, li.ConfigurationID)
		}
	}

	return confIDs
}

// IsMe reports whether the given identity belongs to this local membership set.
// It delegates to the configured IdentityProvider to determine membership.
// A non-nil error means membership could not be determined (the boolean must be ignored).
func (l *LocalMembership) IsMe(ctx context.Context, id token.Identity) (bool, error) {
	return l.IdentityProvider.IsMe(ctx, id)
}

// GetIdentifier returns the configured identifier (label) for the provided token.Identity.
// The method tries both the raw bytes and the string representation of the identity
// when looking up the in-memory mapping.
func (l *LocalMembership) GetIdentifier(ctx context.Context, id token.Identity) (string, error) {
	l.localIdentitiesMutex.RLock()
	defer l.localIdentitiesMutex.RUnlock()

	for _, label := range []string{string(id), id.String()} {
		l.logger.DebugfContext(ctx, "get local identity by label [%s]", utils.Hashable(label))
		r := l.getLocalIdentity(ctx, label)
		if r == nil {
			l.logger.DebugfContext(ctx,
				"local identity not found for label [%s] [%v]",
				logging.Keys(l.localIdentitiesByName),
				logging.Printable(label),
			)

			continue
		}

		return r.Name, nil
	}

	return "", errors.Errorf("identifier not found for id [%s]", id)
}

// GetDefaultIdentifier returns the name of the default identity currently loaded.
// It honors the LocalMembership anonymous flag and only returns an identity
// selectable under the current anonymity mode.
func (l *LocalMembership) GetDefaultIdentifier() string {
	l.localIdentitiesMutex.RLock()
	defer l.localIdentitiesMutex.RUnlock()

	return l.getDefaultIdentifier()
}

// GetIdentityInfo looks up identity information for a given label and produces an IdentityInfo
// that can be used to fetch a token.Identity on demand. The auditInfo bytes are passed to the
// underlying key manager when requesting the identity. The returned IdentityInfo will lazily
// fetch or compute the actual token.Identity when needed.
func (l *LocalMembership) GetIdentityInfo(ctx context.Context, label string, auditInfo []byte) (idriver.IdentityInfo, error) {
	l.localIdentitiesMutex.RLock()
	defer l.localIdentitiesMutex.RUnlock()

	l.logger.DebugfContext(ctx, "get identity info by label [%s][%s]", logging.Printable(label), utils.Hashable(label))
	localIdentity := l.getLocalIdentity(ctx, label)
	if localIdentity == nil {
		return nil, errors.Errorf("local identity not found for label [%s][%v]", utils.Hashable(label), logging.Keys(l.localIdentitiesByName))
	}

	return NewIdentityInfo(localIdentity, func(ctx context.Context) (token.Identity, []byte, error) {
		return localIdentity.GetIdentity(ctx, auditInfo)
	}), nil
}

// RegisterIdentity registers a new identity configuration into the LocalMembership and
// persists it into the identity store if it is successfully added. The function
// acquires a write lock while modifying internal maps/lists.
func (l *LocalMembership) RegisterIdentity(ctx context.Context, idConfig IdentityConfiguration) error {
	l.localIdentitiesMutex.Lock()
	defer l.localIdentitiesMutex.Unlock()

	return l.registerIdentityConfiguration(ctx, &idConfig, l.getDefaultIdentifier() == "")
}

// IDs returns the list of identity names currently loaded in the LocalMembership.
func (l *LocalMembership) IDs() ([]string, error) {
	l.localIdentitiesMutex.RLock()
	defer l.localIdentitiesMutex.RUnlock()

	set := sets.New[string]()
	for _, li := range l.localIdentities {
		set.Add(li.Name)
	}

	return set.ToSlice(), nil
}

// Load initializes LocalMembership from a list of configured identities and optional target
// identities (to give higher priority to the matching ones). It also loads any identities found
// in the persistent identity store. The function will log errors for identities that fail to
// register but will try to continue loading the remaining entries.
func (l *LocalMembership) Load(ctx context.Context, identities []idriver.ConfiguredIdentity, targets []token.Identity) error {
	l.localIdentitiesMutex.Lock()
	defer l.localIdentitiesMutex.Unlock()

	l.logger.Debugf("load identities [%s][%+q]", l.IdentityType, identities)

	l.resetLoadState(targets)

	// prepare all identity configurations
	identityConfigurations, defaults, err := l.toIdentityConfiguration(identities)
	if err != nil {
		return errors.Wrap(err, "failed to prepare identity configurations")
	}
	storedIdentityConfigurations, err := l.storedIdentityConfigurations(ctx)
	if err != nil {
		return errors.Wrap(err, "failed to load stored identity configurations")
	}

	filtered := l.filterStoredConfigurations(identityConfigurations, storedIdentityConfigurations)

	// Configured identities (few, may carry the default flag) are registered
	// sequentially to preserve default-identity semantics.
	l.loadIdentityConfigurations(ctx, identityConfigurations, defaults)
	l.loadStoredConfigurationsParallel(ctx, filtered)
	l.ensureDefaultIdentity()

	l.logger.Debugf("load identities [%s] done", l.IdentityType)

	if err := l.subscribeNotifier(); err != nil {
		return errors.Wrap(err, "failed to subscribe notifier")
	}

	return nil
}

// resetLoadState clears the in-memory identity maps/lists before a (re)load,
// closes any previously loaded key managers, unregisters their routes, and
// records the new set of target identities.
func (l *LocalMembership) resetLoadState(targets []token.Identity) {
	prevKeyManagers := l.keyManagers
	prevConfIDs := l.routedConfIDs()

	l.targetIdentities = targets
	l.keyManagers = nil
	l.localIdentities = make([]*LocalIdentity, 0)
	l.localIdentitiesByName = make(map[string][]LocalIdentityWithPriority, 0)
	l.localIdentitiesByConfig = make(map[string]*LocalIdentity, 0)
	// localIdentitiesByIdentity must be reset with the other three: it is the map both lookup
	// and getLocalIdentity consult after a miss on localIdentitiesByName, so an entry left over
	// from a previous Load would be served as if it were part of the set just loaded.
	l.localIdentitiesByIdentity = make(map[string]*LocalIdentity, 0)

	// Unregister routes before closing key managers so concurrent Resolve calls
	// cannot dispatch to a key manager that is already closed.
	if l.signerRouter != nil && len(prevConfIDs) > 0 {
		l.signerRouter.Unregister(prevConfIDs...)
	}
	for _, km := range prevKeyManagers {
		if c, ok := km.(closer); ok {
			c.Close()
		}
	}
}

// filterStoredConfigurations returns the entries of storedIdentityConfigurations that are not
// already present (matched by ID+URL) in identityConfigurations.
func (l *LocalMembership) filterStoredConfigurations(identityConfigurations []IdentityConfiguration, storedIdentityConfigurations []IdentityConfiguration) []IdentityConfiguration {
	if len(storedIdentityConfigurations) == 0 {
		return nil
	}

	type idURL struct{ id, url string }
	configured := make(map[idURL]struct{}, len(identityConfigurations))
	for _, ic := range identityConfigurations {
		configured[idURL{id: ic.ID, url: ic.URL}] = struct{}{}
	}
	var filtered []IdentityConfiguration
	for _, stored := range storedIdentityConfigurations {
		// if stored is in identityConfigurations, we don't need it
		if _, found := configured[idURL{id: stored.ID, url: stored.URL}]; !found {
			filtered = append(filtered, stored)
		}
	}

	return filtered
}

// loadIdentityConfigurations registers each configuration in ics (with the matching
// entry from defaults), logging but not failing on individual registration errors so
// loading of the remaining entries can continue.
func (l *LocalMembership) loadIdentityConfigurations(ctx context.Context, ics []IdentityConfiguration, defaults []bool) {
	for i, identityConfiguration := range ics {
		l.logger.Debugf("load identity configuration [%+v]", identityConfiguration)
		if err := l.registerIdentityConfiguration(ctx, &identityConfiguration, defaults[i]); err != nil {
			// we log the error so the user can fix it but it shouldn't stop the loading of the service.
			l.logger.Errorf("failed loading identity with err [%s]", err)
		} else {
			l.logger.Debugf("load wallet for identity [%+v] done.", identityConfiguration)
		}
	}
}

// loadStoredConfigurationsParallel loads the stored identity configurations in filtered
// (potentially hundreds of thousands, all non-default). The expensive KeyManager construction
// runs concurrently, then the results are committed to the shared indices sequentially in the
// original iterator order, so identity ordering (fallback default selection, same-name
// tie-breaks) matches the sequential behaviour of loadIdentityConfigurations. Errors are logged
// and skipped, as in loadIdentityConfigurations.
func (l *LocalMembership) loadStoredConfigurationsParallel(ctx context.Context, filtered []IdentityConfiguration) {
	if len(filtered) == 0 {
		return
	}

	l.logger.Infof("loading [%d] stored identity configurations with up to [%d] workers", len(filtered), runtime.NumCPU())
	// translate paths serially: Config does not promise concurrency safety
	for i := range filtered {
		filtered[i].URL = l.config.TranslatePath(filtered[i].URL)
	}
	type prepared struct {
		keyManager KeyManager
		priority   int
		err        error
	}
	results := make([]prepared, len(filtered))
	var g errgroup.Group
	g.SetLimit(runtime.NumCPU())
	for i := range filtered {
		g.Go(func() error {
			identityConfiguration := &filtered[i]
			l.logger.Debugf("load identity configuration [%+v]", identityConfiguration)
			keyManager, priority, err := l.resolveKeyManager(ctx, identityConfiguration)
			results[i] = prepared{keyManager: keyManager, priority: priority, err: err}

			return nil
		})
	}
	_ = g.Wait() // workers never return errors; Wait only synchronises completion

	for i := range filtered {
		identityConfiguration := &filtered[i]
		err1 := results[i].err
		if err1 == nil {
			err1 = l.commitLocalIdentity(ctx, identityConfiguration, results[i].keyManager, results[i].priority, false)
			if err1 == nil {
				continue
			}
		}
		// second chance, load the path as folder (mirrors registerIdentityConfiguration)
		l.logger.Warnf("failed to load local identity at [%s]:[%s]", identityConfiguration.URL, err1)
		if err2 := l.registerLocalIdentities(ctx, identityConfiguration); err2 != nil {
			l.logger.Errorf("failed loading identity with err [%s]", errors.Wrapf(errors.Join(err1, err2), "failed to register local identity"))
		}
	}
}

// ensureDefaultIdentity picks and marks a default identity from the loaded ones when
// none of them was already registered as the default.
func (l *LocalMembership) ensureDefaultIdentity() {
	defaultIdentifier := l.getDefaultIdentifier()
	if len(defaultIdentifier) != 0 {
		l.logger.Debugf("default identifier is [%s]", defaultIdentifier)

		return
	}

	l.logger.Warnf("no default identity, use the first one available")
	if len(l.localIdentities) == 0 {
		l.logger.Warnf("cannot set default identity, no identity available")

		return
	}

	defaultIdentity := l.firstDefaultIdentifier()
	if defaultIdentity == nil {
		l.logger.Warnf("no default identity can be set among the available identities [%d]", len(l.localIdentities))

		return
	}

	// clear the stale flags first: a configured default that is not selectable under
	// anonymity mode keeps Default set, and only one identity may carry it.
	for _, li := range l.localIdentities {
		li.Default = false
	}
	// firstDefaultIdentifier already honors the anonymity mode, so this is selectable.
	defaultIdentity.Default = true
	l.logger.Warnf("default identity is [%s]", defaultIdentity.Name)
}

func (l *LocalMembership) subscribeNotifier() error {
	notifier, err := l.identityDB.Notifier()
	if err != nil {
		if errors.Is(err, storage.ErrNotSupported) {
			logger.Warnf("identity notifier not supported")

			return nil
		}

		return errors.Wrapf(err, "failed to get notifier")
	}

	err = notifier.Subscribe(func(operation idriver.Operation, record idriver.IdentityConfigurationRecord) {
		l.logger.Debugf("received notification: [%v][%v]", operation, record)
		// we care only about insertions in the identity configurations table
		if operation != idriver.Insert {
			return
		}
		// record contains: id, type, url
		if record.Type != l.IdentityType {
			// not for us
			return
		}
		l.handleConfig(record.ID, record.Type, record.URL)
	})
	if err != nil {
		return errors.Wrapf(err, "failed to subscribe to notifier")
	}

	return nil
}

// handleConfig registers the store configuration a change notification points
// at. The store read runs outside the write lock.
func (l *LocalMembership) handleConfig(id, typ, url string) {
	l.logger.Debugf("handle config for [%s:%s:%s]", id, typ, url)
	config, err := l.identityDB.GetConfiguration(context.Background(), id, typ, url)
	if err != nil {
		l.logger.Errorf("failed to get configuration for [%s:%s:%s]: %s", id, typ, url, err)

		return
	}
	if config == nil {
		l.logger.Errorf("configuration not found for [%s:%s:%s]", id, typ, url)

		return
	}

	l.localIdentitiesMutex.Lock()
	defer l.localIdentitiesMutex.Unlock()

	key := l.configKey(config)
	if _, ok := l.localIdentitiesByConfig[key]; ok {
		l.logger.Debugf("configuration [%s] already loaded", key)

		return
	}

	l.logger.Debugf("load identity configuration [%+v]", config)
	if err := l.registerIdentityConfiguration(context.Background(), config, false); err != nil {
		l.logger.Errorf("failed loading identity with err [%s]", err)
	}
}

// getDefaultIdentifier returns the name of the current default identity that is selectable under
// the current anonymity setting (may return empty string). Callers must hold localIdentitiesMutex.
func (l *LocalMembership) getDefaultIdentifier() string {
	for _, li := range l.localIdentities {
		if li.Default && (!l.anonymous || li.Anonymous) {
			return li.Name
		}
	}

	return ""
}

// firstDefaultIdentifier returns the first identity that can be used as default under the current
// anonymity setting (or nil if none exists).
func (l *LocalMembership) firstDefaultIdentifier() *LocalIdentity {
	for _, li := range l.localIdentities {
		if l.anonymous && !li.Anonymous {
			continue
		}

		return li
	}

	return nil
}

func (l *LocalMembership) toIdentityConfiguration(identities []idriver.ConfiguredIdentity) ([]IdentityConfiguration, []bool, error) {
	ics := make([]IdentityConfiguration, len(identities))
	defaults := make([]bool, len(identities))

	for i, ci := range identities {
		optsRaw, err := marshalOpts(ci.Opts)
		if err != nil {
			return nil, nil, errors.WithMessagef(err, "failed to marshal identity options")
		}

		ics[i] = IdentityConfiguration{
			ID:     ci.ID,
			URL:    ci.Path,
			Type:   l.IdentityType,
			Config: optsRaw,
			Raw:    nil,
		}
		defaults[i] = ci.Default
	}

	return ics, defaults, nil
}

func (l *LocalMembership) registerLocalIdentity(ctx context.Context, identityConfig *IdentityConfiguration, defaultIdentity bool) error {
	keyManager, priority, err := l.resolveKeyManager(ctx, identityConfig)
	if err != nil {
		return err
	}

	return l.commitLocalIdentity(ctx, identityConfig, keyManager, priority, defaultIdentity)
}

// resolveKeyManager constructs a KeyManager for the given configuration by
// probing the registered providers in order. It does not mutate the
// LocalMembership identity indices; concurrent use relies on the
// KeyManagerProvider contract.
func (l *LocalMembership) resolveKeyManager(ctx context.Context, identityConfig *IdentityConfiguration) (KeyManager, int, error) {
	// Enforce type up-front so that a UniqueID() computed from this config (by confIDFor, for a
	// configuration not yet in the store) matches the value AddConfiguration will persist for
	// it, and so that the store lookup in confIDFor targets the right row.
	identityConfig.Type = l.IdentityType

	var errs []error
	var keyManager KeyManager
	var priority int
	l.logger.DebugfContext(ctx, "try to load identity with [%d] key managers [%v]", len(l.KeyManagerProviders), l.KeyManagerProviders)
	for i, p := range l.KeyManagerProviders {
		var err error
		var km KeyManager
		km, err = p.Get(ctx, identityConfig)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		if len(km.EnrollmentID()) == 0 {
			errs = append(errs, errors.Errorf("no enrollment id found for identity [%s]", identityConfig.ID))

			continue
		}

		// only assign keyManager if the provider returned a valid enrollment id
		keyManager = km
		priority = i

		break
	}
	if keyManager == nil {
		logger.Errorf("no key manager found for identity [%s], err [%+v]", identityConfig.ID, errs)
		err := errors.Join(errs...)
		if err != nil {
			return nil, 0, errors.Wrapf(err,
				"failed to get a key manager for the passed identity config for [%s:%s]",
				identityConfig.ID,
				identityConfig.URL,
			)
		}

		return nil, 0, errors.Errorf(
			"no key manager found for [%s:%s]",
			identityConfig.ID,
			identityConfig.URL,
		)
	}

	return keyManager, priority, nil
}

// commitLocalIdentity registers a resolved KeyManager with the in-memory
// indices and persists the configuration if not stored yet. Must run on a
// single goroutine at a time (Load and the runtime registration paths hold
// localIdentitiesMutex).
//
// The conf_id the identity is bound under comes from the store whenever the configuration is
// already persisted, and is only computed from the configuration for one that is not. See
// confIDFor.
func (l *LocalMembership) commitLocalIdentity(ctx context.Context, identityConfig *IdentityConfiguration, keyManager KeyManager, priority int, defaultIdentity bool) error {
	l.logger.DebugfContext(ctx, "append local identity for [%s]", identityConfig.ID)

	confID, stored, err := l.confIDFor(ctx, identityConfig)
	if err != nil {
		return errors.Wrapf(err, "failed to resolve conf_id for [%s]", identityConfig.ID)
	}

	if err := l.addLocalIdentity(ctx, identityConfig, confID, keyManager, defaultIdentity, priority); err != nil {
		return errors.Wrapf(err, "failed to add local identity for [%s]", identityConfig.ID)
	}

	if !stored {
		l.logger.DebugfContext(ctx, "does the configuration already exists for [%s]? no, add it", identityConfig.ID)
		if err := l.identityDB.AddConfiguration(ctx, *identityConfig); err != nil {
			return err
		}
	}
	l.logger.DebugfContext(ctx, "added local identity for id [%s], remote [%v]", identityConfig.ID+"@"+keyManager.EnrollmentID(), keyManager.IsRemote())

	return nil
}

// confIDFor returns the conf_id to bind identities of the given configuration under, and
// whether that configuration is already persisted.
//
// For a configuration already in the store the persisted conf_id is returned verbatim, never
// recomputed. That matters across an upgrade that changes how the composite key is encoded:
// IdentityConfiguration.UniqueID then derives a different value for an unchanged
// configuration, while identity_configurations still holds the original one and
// wallets.conf_id references it through a foreign key. Binding under the recomputed value
// makes every subsequent WalletStore.StoreIdentity violate that constraint, so the node can no
// longer register recipients. Reusing the stored value keeps such configurations working and
// keeps nodes on either release in agreement.
//
// For a configuration that is not stored yet, the value is computed from the configuration —
// which is exactly what the AddConfiguration that follows in commitLocalIdentity will write.
func (l *LocalMembership) confIDFor(ctx context.Context, identityConfig *IdentityConfiguration) (string, bool, error) {
	confID, err := l.identityDB.GetConfigurationID(ctx, identityConfig.ID, l.IdentityType, identityConfig.URL)
	if err != nil {
		return "", false, err
	}
	if len(confID) != 0 {
		l.logger.DebugfContext(ctx, "reuse stored conf_id [%s] for [%s]", confID, identityConfig.ID)

		return confID, true, nil
	}

	return identityConfig.UniqueID(), false, nil
}

func (l *LocalMembership) registerIdentityConfiguration(ctx context.Context, identity *IdentityConfiguration, defaultIdentity bool) error {
	// Try to register the local identity
	identity.URL = l.config.TranslatePath(identity.URL)
	err1 := l.registerLocalIdentity(ctx, identity, defaultIdentity)
	if err1 == nil {
		// nothing else needs to be done
		return nil
	}

	// second chance, load the path as folder
	{
		l.logger.Warnf("failed to load local identity at [%s]:[%s]", identity.URL, err1)
		// Does path correspond to a folder containing multiple identities?
		err2 := l.registerLocalIdentities(ctx, identity)
		if err2 != nil {
			return errors.Wrap(errors.Join(err1, err2), "failed to register local identity")
		}
	}

	return nil
}

func (l *LocalMembership) registerLocalIdentities(ctx context.Context, configuration *IdentityConfiguration) error {
	entries, err := os.ReadDir(configuration.URL)
	if err != nil {
		return errors.Wrapf(err, "no valid identities found in [%s]", configuration.URL)
	}
	found := 0
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if err := l.registerLocalIdentity(ctx, &IdentityConfiguration{
			ID:     id,
			URL:    filepath.Join(configuration.URL, id),
			Config: configuration.Config,
		}, false); err != nil {
			errs = append(errs, err)
			l.logger.Errorf("failed registering local identity [%s]: [%s]", id, err)

			continue
		}
		found++
	}
	if found == 0 {
		return errors.Wrapf(errors.Join(errs...), "no valid identities found in [%s]", configuration.URL)
	}

	return nil
}

// addLocalIdentity indexes a resolved KeyManager under the given configuration. confID is the
// conf_id this configuration's identities are bound under, as resolved by confIDFor: it is
// carried on LocalIdentity.ConfigurationID and used as the SignerRouter key, which must be the
// same value WalletStore.GetConfID returns for those identities.
func (l *LocalMembership) addLocalIdentity(ctx context.Context, config *IdentityConfiguration, confID string, keyManager KeyManager, defaultID bool, priority int) error {
	getIdentity, resolvedIdentity, err := l.resolveIdentityGetter(ctx, keyManager)
	if err != nil {
		return err
	}

	name := config.ID
	priority = l.resolveTargetPriority(name, config, keyManager, resolvedIdentity, priority)

	eID := keyManager.EnrollmentID()
	localIdentity := &LocalIdentity{
		Name:            name,
		Default:         defaultID,
		EnrollmentID:    eID,
		Anonymous:       keyManager.Anonymous(),
		GetIdentity:     getIdentity,
		Remote:          keyManager.IsRemote(),
		ConfigurationID: confID,
	}
	l.logger.Debugf("new local identity for [%s:%s] - [%v]", name, eID, localIdentity)

	// Perform external binding before mutating any in-memory indices so a Bind error
	// never leaves LocalMembership half-mutated.
	if !keyManager.Anonymous() {
		if err := l.IdentityProvider.Bind(ctx, l.defaultNetworkIdentity, resolvedIdentity); err != nil {
			return errors.WithMessagef(err, "cannot bind identity for [%s,%s]", resolvedIdentity, eID)
		}
	}

	if defaultID {
		l.setDefaultLocalIdentity(name)
	}

	l.appendLocalIdentityByName(name, localIdentity, priority)

	// deserializer
	l.deserializerManager.AddTypedSignerDeserializer(keyManager.IdentityType(), &TypedSignerDeserializer{KeyManager: keyManager})

	// Track the key manager so Close can release what it owns. Callers of
	// addLocalIdentity hold localIdentitiesMutex (see commitLocalIdentity).
	l.keyManagers = append(l.keyManagers, keyManager)

	// conf_id-pinned routing: register this KeyManager as the sole owner of its conf_id, so
	// Provider can dispatch straight to it instead of scanning every KeyManager registered
	// under the identity's type.
	if l.signerRouter != nil {
		l.signerRouter.Register(confID, keyManager)
	}

	// if the keyManager is not anonymous
	if !keyManager.Anonymous() {
		l.logger.Debugf("adding identity mapping for [%s]", resolvedIdentity)
		l.localIdentitiesByIdentity[resolvedIdentity.String()] = localIdentity
	}

	l.localIdentities = append(l.localIdentities, localIdentity)
	l.localIdentitiesByConfig[l.configKey(config)] = localIdentity

	return nil
}

// resolveIdentityGetter builds the GetIdentityFunc used to obtain a newly loaded
// identity. For anonymous key managers this defers to the key manager on every call
// (so callers can supply arbitrary audit info), and resolvedIdentity is left nil. For
// non-anonymous ones the identity and audit info are fetched once, eagerly, cached in
// the returned closure, and also returned as resolvedIdentity.
func (l *LocalMembership) resolveIdentityGetter(ctx context.Context, keyManager KeyManager) (GetIdentityFunc, token.Identity, error) {
	typedIdentityInfo := &TypedIdentityInfo{
		GetIdentity:      keyManager.Identity,
		IdentityType:     keyManager.IdentityType(),
		EnrollmentID:     keyManager.EnrollmentID(),
		RootIdentity:     l.defaultNetworkIdentity,
		IdentityProvider: l.IdentityProvider,
	}
	if keyManager.Anonymous() {
		// For anonymous key managers we keep the provider function so the identity
		// can be obtained later with arbitrary audit info.
		return typedIdentityInfo.Get, nil, nil
	}

	// For non-anonymous key managers we eagerly fetch the identity and audit
	// info now and cache it to avoid repeated remote calls.
	resolvedIdentity, auditInfo, err := typedIdentityInfo.Get(ctx, nil)
	if err != nil {
		return nil, nil, errors.WithMessagef(err, "failed to get identity")
	}
	getIdentity := func(context.Context, []byte) (token.Identity, []byte, error) {
		return resolvedIdentity, auditInfo, nil
	}

	return getIdentity, resolvedIdentity, nil
}

// resolveTargetPriority raises priority to MaxPriority when resolvedIdentity is one
// of the configured target identities; otherwise it returns priority unchanged.
func (l *LocalMembership) resolveTargetPriority(name string, config *IdentityConfiguration, keyManager KeyManager, resolvedIdentity token.Identity, priority int) int {
	// check for duplicates
	if keyManager.Anonymous() || len(l.targetIdentities) == 0 {
		l.logger.Debugf("no target identity check needed, skip it")

		return priority
	}

	if found := slices.ContainsFunc(l.targetIdentities, resolvedIdentity.Equal); !found {
		// the identity is not in the target identities, we should give it a lower priority
		l.logger.Debugf("identity [%s:%s] not in target identities", name, config.URL)

		return priority
	}

	// give it high priority
	l.logger.Debugf("identity [%s:%s][%s] in target identities", name, config.URL, resolvedIdentity)

	return MaxPriority
}

// setDefaultLocalIdentity clears Default on every currently loaded identity, leaving the
// identity being registered, which carries Default from its own configuration, as the only
// one flagged. The caller must hold localIdentitiesMutex.
func (l *LocalMembership) setDefaultLocalIdentity(name string) {
	l.logger.Infof("set default identity to [%s]", name)
	for _, existing := range l.localIdentities {
		existing.Default = false
	}
}

// appendLocalIdentityByName inserts li (with priority) into the by-name index for name,
// keeping the list sorted by priority.
func (l *LocalMembership) appendLocalIdentityByName(name string, li *LocalIdentity, priority int) {
	// sorted insert at the upper bound: first registered wins ties
	list := l.localIdentitiesByName[name]
	at := sort.Search(len(list), func(i int) bool { return list[i].Priority > priority })
	list = slices.Insert(list, at, LocalIdentityWithPriority{
		Identity: li,
		Priority: priority,
	})
	l.localIdentitiesByName[name] = list

	l.logger.Debugf("new local identity for [%s:%s] - [%d][%v]", name, li.EnrollmentID, len(list), list)
}

// refreshAndGet resolves a label that missed the in-memory maps against the
// identity store. The store is point-queried for that label only: a hit means
// the configuration was registered by another node sharing the store (load
// just that one), a miss means the label is genuinely unknown and returns
// without ever taking the write lock.
func (l *LocalMembership) refreshAndGet(ctx context.Context, label string) *LocalIdentity {
	// Double check: the identity may have been registered while the caller
	// released the read lock.
	l.localIdentitiesMutex.RLock()
	res := l.lookup(label)
	l.localIdentitiesMutex.RUnlock()
	if res != nil {
		return res
	}

	// Configuration ids are stored in text columns, a label that is not valid
	// UTF-8 cannot match any stored configuration.
	if !utf8.ValidString(label) {
		return nil
	}

	l.logger.DebugfContext(ctx, "refresh and get local identity for label [%s]", utils.Hashable(label))
	configurations, err := l.identityDB.ConfigurationsByID(ctx, label, l.IdentityType)
	if err != nil {
		l.logger.ErrorfContext(ctx, "failed to load stored identity configurations for [%s]: %s", utils.Hashable(label), err)

		return nil
	}
	if len(configurations) == 0 {
		return nil
	}

	l.localIdentitiesMutex.Lock()
	defer l.localIdentitiesMutex.Unlock()

	// double check under the write lock: another goroutine may have registered
	// the same configuration meanwhile
	if res := l.lookup(label); res != nil {
		return res
	}

	for _, identityConfiguration := range configurations {
		if _, ok := l.localIdentitiesByConfig[l.configKey(&identityConfiguration)]; ok {
			continue
		}

		l.logger.DebugfContext(ctx, "load identity configuration [%+v]", identityConfiguration)
		if err := l.registerIdentityConfiguration(ctx, &identityConfiguration, false); err != nil {
			l.logger.ErrorfContext(ctx, "failed loading identity with err [%s]", err)
		}
	}

	return l.lookup(label)
}

// lookup returns the local identity bound to label, or nil. The caller must
// hold localIdentitiesMutex.
func (l *LocalMembership) lookup(label string) *LocalIdentity {
	if identities, ok := l.localIdentitiesByName[label]; ok {
		return identities[0].Identity
	}
	if mapped, ok := l.localIdentitiesByIdentity[label]; ok {
		return mapped
	}

	return nil
}

// configKey returns the key under which config is indexed in localIdentitiesByConfig. It
// delegates to IdentityConfiguration.CompositeKey so that this in-memory index and the
// persisted conf_id (IdentityConfiguration.UniqueID, which hashes the same encoding) can never
// disagree on whether two configurations are the same one.
func (l *LocalMembership) configKey(config *IdentityConfiguration) string {
	return config.CompositeKey()
}

func (l *LocalMembership) getLocalIdentity(ctx context.Context, label string) *LocalIdentity {
	l.logger.DebugfContext(ctx, "get local identity by label [%s]", utils.Hashable(label))
	identities, ok := l.localIdentitiesByName[label]
	if ok {
		l.logger.DebugfContext(ctx, "get local identity by name found with label [%s]", utils.Hashable(label))

		return identities[0].Identity
	}
	mapped, ok := l.localIdentitiesByIdentity[label]
	if ok {
		return mapped
	}

	l.logger.DebugfContext(ctx, "local identity not found for label [%s], try to refresh", utils.Hashable(label))

	// The caller holds the read lock via its own defer RUnlock, so it must
	// still hold a read lock by the time this function returns - including
	// when refreshAndGet (or anything it transitively calls, e.g. the
	// identity store) panics. Using defer here, instead of an imperative
	// RLock() call after refreshAndGet returns, guarantees the RLock always
	// runs during stack unwind before the panic propagates further, keeping
	// the reader count balanced for the caller's deferred RUnlock.
	l.localIdentitiesMutex.RUnlock()
	defer l.localIdentitiesMutex.RLock()

	return l.refreshAndGet(ctx, label)
}

func (l *LocalMembership) storedIdentityConfigurations(ctx context.Context) ([]idriver.IdentityConfiguration, error) {
	it, err := l.identityDB.IteratorConfigurations(ctx, l.IdentityType)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get registered identities from kvs")
	}
	if it == nil {
		return nil, nil
	}

	return iterators.ReadAllValues[idriver.IdentityConfiguration](it)
}

// TypedIdentityInfo is a helper that knows how to materialize a typed identity
// (optionally wrapping the underlying identity with an identity type) and
// register/bind the identity descriptor with the identity provider.
//
// The Get method returns the token.Identity to use and any audit info bytes.
type TypedIdentityInfo struct {
	// GetIdentity fetches the identity descriptor (identity + audit info) from
	// the KeyManager. It accepts auditInfo bytes that may be used by remote
	// key managers to produce a specific identity variant.
	GetIdentity  func(context.Context, []byte) (*idriver.IdentityDescriptor, error)
	IdentityType idriver.IdentityType

	EnrollmentID     string
	RootIdentity     token.Identity
	IdentityProvider IdentityProvider
}

func (i *TypedIdentityInfo) Get(ctx context.Context, auditInfo []byte) (token.Identity, []byte, error) {
	// get the identity
	logger.DebugfContext(ctx, "fetch identity")

	identityDescriptor, err := i.GetIdentity(ctx, auditInfo)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to get root identity for [%s]", i.EnrollmentID)
	}
	id := identityDescriptor.Identity
	ai := identityDescriptor.AuditInfo

	typedIdentity := id
	if i.IdentityType != 0 {
		logger.DebugfContext(ctx, "wrap and bind as [%s]", i.IdentityType)
		typedIdentity, err = identity.WrapWithType(i.IdentityType, id)
		if err != nil {
			return nil, nil, errors.Wrapf(err, "failed to wrap identity [%s]", i.IdentityType)
		}
	}

	// register the audit info
	logger.DebugfContext(ctx, "register identity descriptor")
	if err := i.IdentityProvider.RegisterIdentityDescriptor(ctx, identityDescriptor, typedIdentity); err != nil {
		return nil, nil, errors.Wrapf(err, "failed to register identity descriptor for [%s][%s]", id, typedIdentity)
	}

	logger.DebugfContext(ctx, "bind to root identity")
	if err := i.IdentityProvider.Bind(ctx, i.RootIdentity, id, typedIdentity); err != nil {
		return nil, nil, errors.Wrapf(err, "failed to bind identity [%s] to [%s]", id, i.RootIdentity)
	}

	return typedIdentity, ai, nil
}

// TypedSignerDeserializer adapts a KeyManager so it can be used where the
// driver expects an idriver.TypedSignerDeserializer. It forwards DeserializeSigner
// calls to the underlying KeyManager implementation.
type TypedSignerDeserializer struct {
	KeyManager
}

func (t *TypedSignerDeserializer) DeserializeSigner(ctx context.Context, _ idriver.IdentityType, raw []byte) (tdriver.Signer, error) {
	return t.KeyManager.DeserializeSigner(ctx, raw)
}

// signerDeriver is implemented by key managers that can derive a signer from audit info.
type signerDeriver interface {
	DeriveSigner(ctx context.Context, raw []byte, auditInfo []byte) (tdriver.Signer, error)
}

// DeriveSigner derives a signer for raw from auditInfo, if the key manager supports it.
func (t *TypedSignerDeserializer) DeriveSigner(ctx context.Context, _ idriver.IdentityType, raw []byte, auditInfo []byte) (tdriver.Signer, error) {
	d, ok := t.KeyManager.(signerDeriver)
	if !ok {
		return nil, errors.Errorf("key manager [%T] cannot derive signers", t.KeyManager)
	}

	return d.DeriveSigner(ctx, raw, auditInfo)
}

func marshalOpts(opts any) (optsRaw []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.Errorf("panic caught while marshalling identity options: %v", r)
		}
	}()
	optsRaw, err = yaml.Marshal(opts)

	return
}
