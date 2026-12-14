/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package checks

import (
	"context"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	dbcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/common"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// criticalFindingsToLog is unexported, so this file tests it directly rather
// than through report's logging side effect, which has nothing to observe from
// outside the package.
func TestCriticalFindingsToLog(t *testing.T) {
	critical := func(n int) []dbcommon.Finding {
		findings := make([]dbcommon.Finding, n)
		for i := range findings {
			findings[i] = dbcommon.Finding{Severity: dbcommon.SeverityCritical}
		}

		return findings
	}

	t.Run("under the cap logs everything and omits nothing", func(t *testing.T) {
		toLog, omitted := criticalFindingsToLog(critical(3), 20)
		assert.Len(t, toLog, 3)
		assert.Equal(t, 0, omitted)
	})

	t.Run("over the cap logs exactly the cap and counts the rest as omitted", func(t *testing.T) {
		toLog, omitted := criticalFindingsToLog(critical(25), 20)
		assert.Len(t, toLog, 20)
		assert.Equal(t, 5, omitted)
	})

	t.Run("non-critical findings are neither logged nor counted as omitted", func(t *testing.T) {
		findings := append(critical(1), dbcommon.Finding{Severity: dbcommon.SeverityWarning}, dbcommon.Finding{Severity: dbcommon.SeverityInfo})
		toLog, omitted := criticalFindingsToLog(findings, 20)
		assert.Len(t, toLog, 1)
		assert.Equal(t, 0, omitted)
	})

	t.Run("no critical findings logs nothing", func(t *testing.T) {
		toLog, omitted := criticalFindingsToLog(nil, 20)
		assert.Empty(t, toLog)
		assert.Equal(t, 0, omitted)
	})
}

type noopChecksStorage struct{}

//nolint:ireturn // implements checks.Storage
func (noopChecksStorage) AcquireLeadership(context.Context, int64) (Leadership, bool, error) {
	return nil, false, nil
}
func (noopChecksStorage) UpsertFindings(context.Context, []dbdriver.FindingRecord, time.Time) error {
	return nil
}
func (noopChecksStorage) ResolveFindingsNotSeenSince(context.Context, []string, time.Time) (int64, error) {
	return 0, nil
}
func (noopChecksStorage) CountOpenFindings(context.Context) (map[int]int64, error) {
	return nil, nil
}

func TestNewManager_NilMetricsDefaultsToDisabled(t *testing.T) {
	m := NewManager(
		logging.MustGetLogger(),
		noopChecksStorage{},
		nil,
		nil,
		DefaultConfig(),
		RoleOwner,
		token.TMSID{Network: "n", Channel: "c", Namespace: "ns"},
	)
	require.NotNil(t, m.metrics)
	require.NoError(t, m.RunSweep(context.Background()))
}

type blockingChecksStorage struct {
	noopChecksStorage
	entered chan struct{}
	release chan struct{}
}

//nolint:ireturn // implements checks.Storage
func (s *blockingChecksStorage) AcquireLeadership(context.Context, int64) (Leadership, bool, error) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-s.release

	return nil, false, nil
}

func TestRunSweep_RespectsContextWhileWaitingForInFlightSweep(t *testing.T) {
	st := &blockingChecksStorage{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	m := NewManager(
		logging.MustGetLogger(),
		st,
		nil,
		nil,
		DefaultConfig(),
		RoleOwner,
		token.TMSID{Network: "n", Channel: "c", Namespace: "ns"},
	)

	firstDone := make(chan error, 1)
	go func() {
		firstDone <- m.RunSweep(context.Background())
	}()

	<-st.entered

	waitCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := m.RunSweep(waitCtx)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	close(st.release)
	require.NoError(t, <-firstDone)
}

type countingChecksStorage struct {
	noopChecksStorage
	calls int
}

//nolint:ireturn // implements checks.Storage
func (s *countingChecksStorage) AcquireLeadership(context.Context, int64) (Leadership, bool, error) {
	s.calls++

	return nil, false, context.Canceled
}

func TestRunSweep_AlreadyCanceledContextDoesNotAcquireLeadership(t *testing.T) {
	st := &countingChecksStorage{}
	m := NewManager(
		logging.MustGetLogger(),
		st,
		nil,
		nil,
		DefaultConfig(),
		RoleOwner,
		token.TMSID{Network: "n", Channel: "c", Namespace: "ns"},
	)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for range 64 {
		err := m.RunSweep(ctx)
		require.ErrorIs(t, err, context.Canceled)
	}
	assert.Equal(t, 0, st.calls, "cancelled RunSweep must return before AcquireLeadership")
}
