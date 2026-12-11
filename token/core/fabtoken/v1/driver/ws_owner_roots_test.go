/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	idrivermock "github.com/LFDT-Panurus/panurus/token/services/identity/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/services/identity/membership"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto/x509test"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// warnLogger records the Warnf messages.
type warnLogger struct {
	logging.MockLogger
	mu       sync.Mutex
	warnings []string
}

func (l *warnLogger) Warnf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warnings = append(l.warnings, fmt.Sprintf(format, args...))
}

func TestWarnUntrustedOwners(t *testing.T) {
	root := x509test.NewTestCertificate(t, x509test.NewTestCATemplate("owner-root"), nil)
	owner := func(cert *x509test.TestCertificate) (tdriver.Identity, []byte) {
		id, err := identity.WrapWithType(x509.IdentityType, cert.PEM)
		require.NoError(t, err)
		rh, err := crypto.RevocationHandleFromCert(cert.Cert)
		require.NoError(t, err)
		info, err := (&x509.AuditInfo{EID: "alice", RH: rh}).Bytes()
		require.NoError(t, err)

		return id, info
	}
	legitID, legitInfo := owner(x509test.NewTestCertificate(t, x509test.NewTestLeafTemplate("alice"), root))
	forgedID, forgedInfo := owner(x509test.NewTestCertificate(t, x509test.NewTestLeafTemplate("alice"), nil))

	checker, err := newOwnerChainChecker(&setup.PublicParams{X509OwnerRoots: [][]byte{root.PEM}})
	require.NoError(t, err)
	eidrh := newEIDRHDeserializer(checker)
	role := &idrivermock.Role{}
	role.IdentityIDsReturns([]string{"legit", "forged", "missing"}, nil)
	role.GetIdentityInfoStub = func(_ context.Context, id string) (idriver.IdentityInfo, error) {
		get := func(context.Context) (tdriver.Identity, []byte, error) {
			switch id {
			case "legit":
				return legitID, legitInfo, nil
			case "forged":
				return forgedID, forgedInfo, nil
			}

			return nil, nil, errors.New("not found")
		}

		return membership.NewIdentityInfo(&membership.LocalIdentity{Name: id}, get), nil
	}

	logger := &warnLogger{}
	warnUntrustedOwners(t.Context(), logger, role, eidrh)
	require.Len(t, logger.warnings, 2)
	assert.Contains(t, logger.warnings[0], "local owner identity [forged] fails the x509 owner checks")
	assert.Contains(t, logger.warnings[0], "does not chain")
	assert.Contains(t, logger.warnings[1], "failed to get local owner identity [missing]")

	role.IdentityIDsReturns(nil, errors.New("boom"))
	logger = &warnLogger{}
	warnUntrustedOwners(t.Context(), logger, role, eidrh)
	require.Len(t, logger.warnings, 1)
	assert.Contains(t, logger.warnings[0], "failed to list local owner identities")
}

func TestOwnerRootsWarningRole(t *testing.T) {
	root := x509test.NewTestCertificate(t, x509test.NewTestCATemplate("owner-root"), nil)
	forged := x509test.NewTestCertificate(t, x509test.NewTestLeafTemplate("alice"), nil)
	forgedID, err := identity.WrapWithType(x509.IdentityType, forged.PEM)
	require.NoError(t, err)
	rh, err := crypto.RevocationHandleFromCert(forged.Cert)
	require.NoError(t, err)
	forgedInfo, err := (&x509.AuditInfo{EID: "alice", RH: rh}).Bytes()
	require.NoError(t, err)

	checker, err := newOwnerChainChecker(&setup.PublicParams{X509OwnerRoots: [][]byte{root.PEM}})
	require.NoError(t, err)
	eidrh := newEIDRHDeserializer(checker)

	newRole := func() *idrivermock.Role {
		role := &idrivermock.Role{}
		role.GetIdentityInfoStub = func(_ context.Context, id string) (idriver.IdentityInfo, error) {
			get := func(context.Context) (tdriver.Identity, []byte, error) {
				return forgedID, forgedInfo, nil
			}

			return membership.NewIdentityInfo(&membership.LocalIdentity{Name: id}, get), nil
		}

		return role
	}

	// only the identities added by the registration are checked
	role := newRole()
	role.IdentityIDsReturnsOnCall(0, []string{"old"}, nil)
	role.IdentityIDsReturnsOnCall(1, []string{"old", "new"}, nil)
	logger := &warnLogger{}
	wrapped := &ownerRootsWarningRole{Role: role, logger: logger, eidrh: eidrh}
	cfg := idriver.IdentityConfiguration{ID: "new"}
	require.NoError(t, wrapped.RegisterIdentity(t.Context(), cfg))
	require.Equal(t, 1, role.RegisterIdentityCallCount())
	_, gotCfg := role.RegisterIdentityArgsForCall(0)
	assert.Equal(t, cfg, gotCfg)
	require.Len(t, logger.warnings, 1)
	assert.Contains(t, logger.warnings[0], "local owner identity [new] fails the x509 owner checks")
	assert.Equal(t, 1, role.GetIdentityInfoCallCount())

	// an identity registered again under an existing ID is checked
	role = newRole()
	role.IdentityIDsReturns([]string{"old", "new"}, nil)
	logger = &warnLogger{}
	wrapped = &ownerRootsWarningRole{Role: role, logger: logger, eidrh: eidrh}
	require.NoError(t, wrapped.RegisterIdentity(t.Context(), cfg))
	require.Len(t, logger.warnings, 1)
	assert.Contains(t, logger.warnings[0], "local owner identity [new] fails the x509 owner checks")
	assert.Equal(t, 1, role.GetIdentityInfoCallCount())

	// a failed registration is returned and checks nothing
	role = newRole()
	role.RegisterIdentityReturns(errors.New("boom"))
	logger = &warnLogger{}
	wrapped = &ownerRootsWarningRole{Role: role, logger: logger, eidrh: eidrh}
	require.EqualError(t, wrapped.RegisterIdentity(t.Context(), cfg), "boom")
	assert.Empty(t, logger.warnings)
	assert.Zero(t, role.GetIdentityInfoCallCount())

	// a listing failure only logs a warning
	role = newRole()
	role.IdentityIDsReturnsOnCall(0, nil, errors.New("list"))
	logger = &warnLogger{}
	wrapped = &ownerRootsWarningRole{Role: role, logger: logger, eidrh: eidrh}
	require.NoError(t, wrapped.RegisterIdentity(t.Context(), cfg))
	require.Len(t, logger.warnings, 1)
	assert.Contains(t, logger.warnings[0], "failed to list local owner identities")
	assert.Zero(t, role.GetIdentityInfoCallCount())

	role = newRole()
	role.IdentityIDsReturnsOnCall(0, []string{"old"}, nil)
	role.IdentityIDsReturnsOnCall(1, nil, errors.New("list"))
	logger = &warnLogger{}
	wrapped = &ownerRootsWarningRole{Role: role, logger: logger, eidrh: eidrh}
	require.NoError(t, wrapped.RegisterIdentity(t.Context(), cfg))
	require.Len(t, logger.warnings, 1)
	assert.Contains(t, logger.warnings[0], "failed to list local owner identities")
}

// TestOwnerRootsWarningRole_Concurrent checks that concurrent registrations warn once for each identity.
func TestOwnerRootsWarningRole_Concurrent(t *testing.T) {
	root := x509test.NewTestCertificate(t, x509test.NewTestCATemplate("owner-root"), nil)
	forged := x509test.NewTestCertificate(t, x509test.NewTestLeafTemplate("alice"), nil)
	forgedID, err := identity.WrapWithType(x509.IdentityType, forged.PEM)
	require.NoError(t, err)
	rh, err := crypto.RevocationHandleFromCert(forged.Cert)
	require.NoError(t, err)
	forgedInfo, err := (&x509.AuditInfo{EID: "alice", RH: rh}).Bytes()
	require.NoError(t, err)
	checker, err := newOwnerChainChecker(&setup.PublicParams{X509OwnerRoots: [][]byte{root.PEM}})
	require.NoError(t, err)

	var mu sync.Mutex
	var ids []string
	entered := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{})}
	releaseA := make(chan struct{})
	role := &idrivermock.Role{}
	role.IdentityIDsStub = func() ([]string, error) {
		mu.Lock()
		defer mu.Unlock()

		return append([]string(nil), ids...), nil
	}
	role.RegisterIdentityStub = func(_ context.Context, config idriver.IdentityConfiguration) error {
		close(entered[config.ID])
		if config.ID == "a" {
			<-releaseA
		}
		mu.Lock()
		defer mu.Unlock()
		ids = append(ids, config.ID)

		return nil
	}
	role.GetIdentityInfoStub = func(_ context.Context, id string) (idriver.IdentityInfo, error) {
		get := func(context.Context) (tdriver.Identity, []byte, error) {
			return forgedID, forgedInfo, nil
		}

		return membership.NewIdentityInfo(&membership.LocalIdentity{Name: id}, get), nil
	}
	logger := &warnLogger{}
	wrapped := &ownerRootsWarningRole{Role: role, logger: logger, eidrh: newEIDRHDeserializer(checker)}

	var wg sync.WaitGroup
	register := func(id string) {
		defer wg.Done()
		assert.NoError(t, wrapped.RegisterIdentity(t.Context(), idriver.IdentityConfiguration{ID: id}))
	}
	wg.Add(2)
	go register("a")
	<-entered["a"]
	go register("b")
	// b must wait for a to complete
	isClosed := func(c chan struct{}) bool {
		select {
		case <-c:
			return true
		default:
			return false
		}
	}
	assert.Never(t, func() bool { return isClosed(entered["b"]) }, 100*time.Millisecond, 5*time.Millisecond)
	close(releaseA)
	wg.Wait()

	require.Len(t, logger.warnings, 2)
	assert.Contains(t, logger.warnings[0], "local owner identity [a] fails the x509 owner checks")
	assert.Contains(t, logger.warnings[1], "local owner identity [b] fails the x509 owner checks")
}
