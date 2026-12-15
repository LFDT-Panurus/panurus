/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/db"
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// notifyStatusVia adapts the flat NotifyStatus mock signature to a
// StatusSupport's event-based Notify, so poller pushes reach the channels the
// view registered on the same support.
func notifyStatusVia(support *common.StatusSupport) func(context.Context, string, token.TxStatus, string) {
	return func(ctx context.Context, txID string, status token.TxStatus, message string) {
		support.Notify(common.StatusEvent{Ctx: ctx, TxID: txID, ValidationCode: status, ValidationMessage: message})
	}
}

type testFinalityViewContext struct {
	ctx                   *mock.Context
	transactionDBProvider *mock.TransactionDBProvider
	transactionDB         *mock.TransactionDB
	auditDBProvider       *mock.AuditDBProvider
	auditDB               *mock.TransactionDB
}

func newTestFinalityViewContext(t *testing.T) *testFinalityViewContext {
	t.Helper()

	ctx := &mock.Context{}
	ctx.ContextReturns(t.Context())

	// Back the listener methods with a real StatusSupport so the shared
	// fallback poller sees the registrations the view makes and its
	// NotifyStatus reaches the view's channel, like the production store
	// services.
	transactionDB := &mock.TransactionDB{}
	transactionDBSupport := common.NewStatusSupport()
	transactionDB.AddStatusListenerStub = transactionDBSupport.AddStatusListener
	transactionDB.DeleteStatusListenerStub = transactionDBSupport.DeleteStatusListener
	transactionDB.ListenerTxIDsStub = transactionDBSupport.ListenerTxIDs
	transactionDB.NotifyStatusStub = notifyStatusVia(transactionDBSupport)
	transactionDBProvider := &mock.TransactionDBProvider{}
	transactionDBProvider.TransactionDBReturns(transactionDB, nil)

	auditDB := &mock.TransactionDB{}
	auditDBSupport := common.NewStatusSupport()
	auditDB.AddStatusListenerStub = auditDBSupport.AddStatusListener
	auditDB.DeleteStatusListenerStub = auditDBSupport.DeleteStatusListener
	auditDB.ListenerTxIDsStub = auditDBSupport.ListenerTxIDs
	auditDB.NotifyStatusStub = notifyStatusVia(auditDBSupport)
	auditDBProvider := &mock.AuditDBProvider{}
	auditDBProvider.AuditDBReturns(auditDB, nil)

	ctx.GetServiceReturnsOnCall(0, transactionDBProvider, nil)
	ctx.GetServiceReturnsOnCall(1, auditDBProvider, nil)

	return &testFinalityViewContext{
		ctx:                   ctx,
		transactionDBProvider: transactionDBProvider,
		transactionDB:         transactionDB,
		auditDBProvider:       auditDBProvider,
		auditDB:               auditDB,
	}
}

type finalityViewTestCase struct {
	name          string
	prepare       func(*testFinalityViewContext)
	opts          []ttx.TxOption
	expectError   bool
	errorContains string
	expectErr     error
}

func TestFinalityView(t *testing.T) {
	testCases := []finalityViewTestCase{
		{
			name: "transaction unknown",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Unknown, nil)
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
			},
			expectError:   true,
			errorContains: "transaction [tx_id] is unknown for [network,channel,namespace]",
			expectErr:     ttx.ErrTransactionUnknown,
		},
		{
			name: "transaction confirmed in transaction db",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Confirmed, nil)
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
			},
			expectError: false,
		},
		{
			name: "transaction confirmed in audit db",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Unknown, nil)
				c.auditDB.GetStatusReturns(ttxdb.Confirmed, nil)
			},
			expectError: false,
		},
		{
			name: "transaction deleted in transaction db",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Deleted, nil)
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
			},
			expectError:   true,
			errorContains: "transaction [tx_id] is not valid",
			expectErr:     ttx.ErrFinalityInvalidTransaction,
		},
		{
			name: "transaction deleted in audit db",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Unknown, nil)
				c.auditDB.GetStatusReturns(ttxdb.Deleted, nil)
			},
			expectError:   true,
			errorContains: "transaction [tx_id] is not valid",
			expectErr:     ttx.ErrFinalityInvalidTransaction,
		},
		{
			name: "wait for event confirmed",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Pending, nil)
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
				c.transactionDB.AddStatusListenerStub = func(txID string, ch chan db.TransactionStatusEvent) {
					go func() {
						ch <- db.TransactionStatusEvent{
							TxID:           txID,
							ValidationCode: ttxdb.Confirmed,
							Ctx:            t.Context(),
						}
					}()
				}
			},
			expectError: false,
		},
		{
			name: "wait for event invalid",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Pending, nil)
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
				c.transactionDB.AddStatusListenerStub = func(txID string, ch chan db.TransactionStatusEvent) {
					go func() {
						ch <- db.TransactionStatusEvent{
							TxID:           txID,
							ValidationCode: ttxdb.Deleted,
							Ctx:            t.Context(),
						}
					}()
				}
			},
			expectError:   true,
			errorContains: "transaction [tx_id] is not valid",
			expectErr:     ttx.ErrFinalityInvalidTransaction,
		},
		{
			name: "timeout waiting for event",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Pending, nil)
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
				// No event sent
			},
			expectError:   true,
			errorContains: "failed to listen to transaction [tx_id] for timeout",
			expectErr:     ttx.ErrFinalityTimeout,
		},
		{
			name: "failed to compile options",
			opts: []ttx.TxOption{
				func(o *ttx.TxOptions) error {
					return errors.New("boom")
				},
			},
			expectError:   true,
			errorContains: "failed to compile options",
		},
		{
			name: "failed to get transaction db",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDBProvider.TransactionDBReturns(nil, errors.New("db error"))
			},
			expectError:   true,
			errorContains: "db error",
		},
		{
			name: "failed to get audit db",
			prepare: func(c *testFinalityViewContext) {
				c.auditDBProvider.AuditDBReturns(nil, errors.New("db error"))
			},
			expectError:   true,
			errorContains: "db error",
		},
		{
			name: "poller fallback confirmed",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Pending, nil)
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
				c.transactionDB.GetStatusesReturns(map[string]token.TxStatus{
					"tx_id": ttxdb.Confirmed,
				}, nil)
			},
			opts: []ttx.TxOption{
				ttx.WithTimeout(2 * time.Second),
				ttx.WithPollingTimeout(100 * time.Millisecond),
			},
			expectError: false,
		},
		{
			name: "poller fallback deleted",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Pending, nil)
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
				c.transactionDB.GetStatusesReturns(map[string]token.TxStatus{
					"tx_id": ttxdb.Deleted,
				}, nil)
			},
			opts: []ttx.TxOption{
				ttx.WithTimeout(2 * time.Second),
				ttx.WithPollingTimeout(100 * time.Millisecond),
			},
			expectError:   true,
			errorContains: "transaction [tx_id] is not valid",
			expectErr:     ttx.ErrFinalityInvalidTransaction,
		},
		{
			name: "poller fallback error then confirmed",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Pending, nil)
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
				c.transactionDB.GetStatusesReturnsOnCall(0, nil, errors.New("transient error"))
				c.transactionDB.GetStatusesReturns(map[string]token.TxStatus{
					"tx_id": ttxdb.Confirmed,
				}, nil)
			},
			opts: []ttx.TxOption{
				ttx.WithTimeout(2 * time.Second),
				ttx.WithPollingTimeout(100 * time.Millisecond),
			},
			expectError: false,
		},
		{
			name: "initial get status error then poller confirmed",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturnsOnCall(0, ttxdb.Pending, nil)                         // call check
				c.transactionDB.GetStatusReturnsOnCall(1, ttxdb.Unknown, errors.New("initial error")) // dbFinality initial check
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
				c.transactionDB.GetStatusesReturns(map[string]token.TxStatus{
					"tx_id": ttxdb.Confirmed,
				}, nil)
			},
			opts: []ttx.TxOption{
				ttx.WithTimeout(2 * time.Second),
				ttx.WithPollingTimeout(100 * time.Millisecond),
			},
			expectError: false,
		},
		{
			name: "empty transaction id",
			opts: []ttx.TxOption{
				ttx.WithTxID(""),
				ttx.WithTMSID(token.TMSID{Network: "network", Channel: "channel", Namespace: "namespace"}),
			},
			expectError:   true,
			errorContains: "transaction ID cannot be empty",
			expectErr:     ttx.ErrInvalidInput,
		},
		{
			name: "negative timeout",
			opts: []ttx.TxOption{
				ttx.WithTxID("tx_id"),
				ttx.WithTMSID(token.TMSID{Network: "network", Channel: "channel", Namespace: "namespace"}),
				ttx.WithTimeout(-1 * time.Second),
			},
			expectError:   true,
			errorContains: "timeout cannot be negative",
			expectErr:     ttx.ErrInvalidInput,
		},
		{
			name: "timeout exceeds 24 hours",
			opts: []ttx.TxOption{
				ttx.WithTxID("tx_id"),
				ttx.WithTMSID(token.TMSID{Network: "network", Channel: "channel", Namespace: "namespace"}),
				ttx.WithTimeout(25 * time.Hour),
			},
			expectError:   true,
			errorContains: "timeout cannot exceed 24 hours",
			expectErr:     ttx.ErrInvalidInput,
		},
		{
			name: "custom polling timeout",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Confirmed, nil)
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
			},
			opts: []ttx.TxOption{
				ttx.WithPollingTimeout(500 * time.Millisecond),
			},
			expectError: false,
		},
		{
			name: "invalid polling timeout",
			opts: []ttx.TxOption{
				ttx.WithTxID("tx_id"),
				ttx.WithTMSID(token.TMSID{Network: "network", Channel: "channel", Namespace: "namespace"}),
				ttx.WithPollingTimeout(0),
			},
			expectError:   true,
			errorContains: "polling timeout must be positive",
			expectErr:     ttx.ErrInvalidInput,
		},
		{
			name: "status lookup error is surfaced rather than ErrTransactionUnknown",
			prepare: func(c *testFinalityViewContext) {
				c.transactionDB.GetStatusReturns(ttxdb.Unknown, errors.New("db query failed"))
				c.auditDB.GetStatusReturns(ttxdb.Unknown, nil)
			},
			expectError:   true,
			errorContains: "db query failed",
		},
		{
			name:          "txID containing NUL byte is rejected",
			opts:          []ttx.TxOption{ttx.WithTxID("tx\x00bad")},
			expectError:   true,
			expectErr:     ttx.ErrInvalidInput,
			errorContains: "NUL byte",
		},
		{
			name:          "txID with invalid UTF-8 is rejected",
			opts:          []ttx.TxOption{ttx.WithTxID(string([]byte{0xff, 0xfe}))},
			expectError:   true,
			expectErr:     ttx.ErrInvalidInput,
			errorContains: "valid UTF-8",
		},
		{
			name:          "oversized txID is rejected",
			opts:          []ttx.TxOption{ttx.WithTxID(strings.Repeat("a", 513))},
			expectError:   true,
			expectErr:     ttx.ErrInvalidInput,
			errorContains: "exceeds maximum",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			runFinalityViewTestCase(t, tc)
		})
	}
}

func runFinalityViewTestCase(t *testing.T, tc finalityViewTestCase) {
	t.Helper()
	testCtx := newTestFinalityViewContext(t)
	if tc.prepare != nil {
		tc.prepare(testCtx)
	}

	opts := []ttx.TxOption{
		ttx.WithTxID("tx_id"),
		ttx.WithTMSID(token.TMSID{Network: "network", Channel: "channel", Namespace: "namespace"}),
		ttx.WithTimeout(100 * time.Millisecond),
	}
	if len(tc.opts) > 0 {
		opts = append(opts, tc.opts...)
	}

	v := ttx.NewFinalityWithOpts(opts...)

	_, err := v.Call(testCtx.ctx)

	if tc.expectError {
		require.Error(t, err)
		if len(tc.errorContains) != 0 {
			assert.Contains(t, err.Error(), tc.errorContains)
		}
		if tc.expectErr != nil {
			require.ErrorIs(t, err, tc.expectErr)
		}

		return
	}

	require.NoError(t, err)
}
