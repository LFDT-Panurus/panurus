/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package db

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/config"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/common/mock"
	"github.com/LFDT-Panurus/panurus/token/services/storage/services/checks"
	checksmock "github.com/LFDT-Panurus/panurus/token/services/storage/services/checks/mock"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNewAuditorCheckServiceProvider verifies that NewAuditorCheckServiceProvider
// correctly initializes an AuditorCheckServiceProvider with the given dependencies.
func TestNewAuditorCheckServiceProvider(t *testing.T) {
	tmsProvider := &mock.TokenManagementServiceProvider{}
	networkProvider := &mock.NetworkProvider{}
	checkers := []common.NamedFindingChecker{
		{Name: "checker1", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
		{Name: "checker2", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
	}

	provider := NewAuditorCheckServiceProvider(tmsProvider, networkProvider, checkers, nil, nil)

	assert.NotNil(t, provider)
	assert.Equal(t, tmsProvider, provider.tmsProvider)
	assert.Equal(t, networkProvider, provider.networkProvider)
	assert.Equal(t, checkers, provider.checkers)
}

// TestAuditorCheckServiceProvider_CheckService verifies that CheckService
// creates a check service with default and custom checkers.
func TestAuditorCheckServiceProvider_CheckService(t *testing.T) {
	tmsProvider := &mock.TokenManagementServiceProvider{}
	networkProvider := &mock.NetworkProvider{}
	checkers := []common.NamedFindingChecker{
		{Name: "checker1", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
	}

	provider := NewAuditorCheckServiceProvider(tmsProvider, networkProvider, checkers, nil, nil)

	tmsID := token.TMSID{
		Network:   "test-network",
		Channel:   "test-channel",
		Namespace: "test-namespace",
	}

	// Note: This test will return a service but we can't fully test it without mocking the dependencies
	// The actual CheckService creation requires valid auditdb and tokens services
	service, err := provider.CheckService(tmsID, nil, nil)

	// We expect the service to be created even with nil dependencies
	// as the common.NewChecksService should handle it
	assert.NotNil(t, service)
	assert.NoError(t, err)
}

// TestNewOwnerCheckServiceProvider verifies that NewOwnerCheckServiceProvider
// correctly initializes an OwnerCheckServiceProvider with the given dependencies.
func TestNewOwnerCheckServiceProvider(t *testing.T) {
	tmsProvider := &mock.TokenManagementServiceProvider{}
	networkProvider := &mock.NetworkProvider{}
	checkers := []common.NamedFindingChecker{
		{Name: "checker1", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
		{Name: "checker2", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
	}

	provider := NewOwnerCheckServiceProvider(tmsProvider, networkProvider, checkers, nil, nil)

	assert.NotNil(t, provider)
	assert.Equal(t, tmsProvider, provider.tmsProvider)
	assert.Equal(t, networkProvider, provider.networkProvider)
	assert.Equal(t, checkers, provider.checkers)
}

// TestOwnerCheckServiceProvider_CheckService verifies that CheckService
// creates a check service with default and custom checkers.
func TestOwnerCheckServiceProvider_CheckService(t *testing.T) {
	tmsProvider := &mock.TokenManagementServiceProvider{}
	networkProvider := &mock.NetworkProvider{}
	checkers := []common.NamedFindingChecker{
		{Name: "checker1", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
	}

	provider := NewOwnerCheckServiceProvider(tmsProvider, networkProvider, checkers, nil, nil)

	tmsID := token.TMSID{
		Network:   "test-network",
		Channel:   "test-channel",
		Namespace: "test-namespace",
	}

	// Note: This test will return a service but we can't fully test it without mocking the dependencies
	service, err := provider.CheckService(tmsID, nil, nil)

	// We expect the service to be created even with nil dependencies
	assert.NotNil(t, service)
	assert.NoError(t, err)
}

// TestAuditorCheckServiceProvider_WithMultipleCheckers verifies that the provider
// correctly handles multiple custom checkers.
func TestAuditorCheckServiceProvider_WithMultipleCheckers(t *testing.T) {
	tmsProvider := &mock.TokenManagementServiceProvider{}
	networkProvider := &mock.NetworkProvider{}

	// Test with multiple checkers
	checkers := []common.NamedFindingChecker{
		{Name: "checker1", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
		{Name: "checker2", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
		{Name: "checker3", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
	}

	provider := NewAuditorCheckServiceProvider(tmsProvider, networkProvider, checkers, nil, nil)
	require.NotNil(t, provider)
	assert.Len(t, provider.checkers, 3)
}

// TestOwnerCheckServiceProvider_WithMultipleCheckers verifies that the provider
// correctly handles multiple custom checkers.
func TestOwnerCheckServiceProvider_WithMultipleCheckers(t *testing.T) {
	tmsProvider := &mock.TokenManagementServiceProvider{}
	networkProvider := &mock.NetworkProvider{}

	// Test with multiple checkers
	checkers := []common.NamedFindingChecker{
		{Name: "checker1", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
		{Name: "checker2", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
		{Name: "checker3", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
	}

	provider := NewOwnerCheckServiceProvider(tmsProvider, networkProvider, checkers, nil, nil)
	require.NotNil(t, provider)
	assert.Len(t, provider.checkers, 3)
}

// TestAuditorCheckServiceProvider_WithEmptyCheckers verifies that the provider
// works correctly with an empty checkers list.
func TestAuditorCheckServiceProvider_WithEmptyCheckers(t *testing.T) {
	tmsProvider := &mock.TokenManagementServiceProvider{}
	networkProvider := &mock.NetworkProvider{}
	checkers := []common.NamedFindingChecker{}

	provider := NewAuditorCheckServiceProvider(tmsProvider, networkProvider, checkers, nil, nil)
	require.NotNil(t, provider)
	assert.Empty(t, provider.checkers)
}

// TestOwnerCheckServiceProvider_WithEmptyCheckers verifies that the provider
// works correctly with an empty checkers list.
func TestOwnerCheckServiceProvider_WithEmptyCheckers(t *testing.T) {
	tmsProvider := &mock.TokenManagementServiceProvider{}
	networkProvider := &mock.NetworkProvider{}
	checkers := []common.NamedFindingChecker{}

	provider := NewOwnerCheckServiceProvider(tmsProvider, networkProvider, checkers, nil, nil)
	require.NotNil(t, provider)
	assert.Empty(t, provider.checkers)
}

// TestAuditorCheckServiceProvider_WithNilProviders verifies that the provider
// can be created with nil TMS and network providers.
func TestAuditorCheckServiceProvider_WithNilProviders(t *testing.T) {
	checkers := []common.NamedFindingChecker{
		{Name: "checker1", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
	}

	// Test with nil providers - should still create the provider
	provider := NewAuditorCheckServiceProvider(nil, nil, checkers, nil, nil)
	require.NotNil(t, provider)
	assert.Nil(t, provider.tmsProvider)
	assert.Nil(t, provider.networkProvider)
	assert.Len(t, provider.checkers, 1)
}

// TestOwnerCheckServiceProvider_WithNilProviders verifies that the provider
// can be created with nil TMS and network providers.
func TestOwnerCheckServiceProvider_WithNilProviders(t *testing.T) {
	checkers := []common.NamedFindingChecker{
		{Name: "checker1", Checker: func(ctx context.Context) ([]common.Finding, error) { return nil, nil }},
	}

	// Test with nil providers - should still create the provider
	provider := NewOwnerCheckServiceProvider(nil, nil, checkers, nil, nil)
	require.NotNil(t, provider)
	assert.Nil(t, provider.tmsProvider)
	assert.Nil(t, provider.networkProvider)
	assert.Len(t, provider.checkers, 1)
}

// failingConfiguration always errors, which ConfigFor (called by sweeper.start) falls back to
// checks.DefaultConfig() for - enough to exercise sweeper.start's real Start()-then-track path
// without needing a working *config.Configuration.
type failingConfiguration struct{}

func (failingConfiguration) ConfigurationFor(_, _, _ string) (*config.Configuration, error) {
	return nil, errors.New("no configuration in this test")
}

// TestSweeper_StartTracksTheManagerBeforeReturning is the regression test for a leak on
// shutdown racing init: sweeper.start used to append the manager to s.managers only after
// Start() returned, so a Stop() landing in that window would never see it and never stop it,
// leaking its goroutine (and, on postgres, the advisory-lock connection it holds). start() now
// holds s.mu across Start() and the append together, so a successfully started manager is
// always immediately visible to, and stoppable by, Stop().
func TestSweeper_StartTracksTheManagerBeforeReturning(t *testing.T) {
	s := &sweeper{configuration: failingConfiguration{}}
	tmsID := token.TMSID{Network: "n1", Channel: "c1", Namespace: "ns1"}

	err := s.start(
		&mock.TokenManagementServiceProvider{},
		&mock.NetworkProvider{},
		nil,
		&checksmock.Storage{},
		nil,
		tmsID,
		nil,
		checks.RoleOwner,
		0,
	)
	require.NoError(t, err)

	s.mu.Lock()
	require.Len(t, s.managers, 1, "a successfully started manager must be tracked immediately")
	s.mu.Unlock()

	require.NoError(t, s.Stop())

	s.mu.Lock()
	assert.Empty(t, s.managers, "Stop must clear the tracked managers")
	s.mu.Unlock()
}

// TestSweeper_StartIsIdempotentPerStore is the regression test for a goroutine (and, on
// postgres, advisory-lock connection) leak when a TMS build is retried. CheckService, which
// calls sweeper.start, is not guaranteed to run exactly once per TMS: a build that fails after
// CheckService has already run (e.g. on a later GetNetwork step) is retried, and the lazy
// service provider does not cache failed builds, so start runs again for the same store. start
// must start at most one manager per (tmsID, role): the second and later calls find a manager
// already tracked and do nothing.
func TestSweeper_StartIsIdempotentPerStore(t *testing.T) {
	s := &sweeper{configuration: failingConfiguration{}}
	tmsID := token.TMSID{Network: "n1", Channel: "c1", Namespace: "ns1"}

	start := func() error {
		return s.start(
			&mock.TokenManagementServiceProvider{},
			&mock.NetworkProvider{},
			nil,
			&checksmock.Storage{},
			nil,
			tmsID,
			nil,
			checks.RoleOwner,
			0,
		)
	}

	require.NoError(t, start())
	require.NoError(t, start(), "a retried build must not fail")
	require.NoError(t, start(), "a retried build must not fail")

	s.mu.Lock()
	require.Len(t, s.managers, 1, "a store must have at most one manager no matter how many times start runs")
	s.mu.Unlock()

	// A different store (same TMS, other role) is independent and still gets its own manager.
	require.NoError(t, s.start(
		&mock.TokenManagementServiceProvider{},
		&mock.NetworkProvider{},
		nil,
		&checksmock.Storage{},
		nil,
		tmsID,
		nil,
		checks.RoleAuditor,
		0,
	))

	s.mu.Lock()
	require.Len(t, s.managers, 2, "a distinct store must get its own manager")
	s.mu.Unlock()

	require.NoError(t, s.Stop())

	s.mu.Lock()
	assert.Empty(t, s.managers, "Stop must clear the tracked managers")
	s.mu.Unlock()
}
