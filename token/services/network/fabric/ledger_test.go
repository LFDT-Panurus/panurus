/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failingLedger struct {
	fdriver.Ledger
	err error
}

//nolint:ireturn // implements the FSC driver.Ledger interface
func (l *failingLedger) GetTransactionByID(context.Context, string) (fdriver.ProcessedTransaction, error) {
	return nil, l.err
}

type failingChannel struct {
	fdriver.Channel
	l fdriver.Ledger
}

func (c *failingChannel) Ledger() fdriver.Ledger       { return c.l }
func (c *failingChannel) Committer() fdriver.Committer { return nil }

// TestLedgerGetTransactionStatus_NotFound checks that only the peer's "no such
// transaction ID" answer is reported as driver.ErrTxNotFound.
func TestLedgerGetTransactionStatus_NotFound(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		notFound bool
	}{
		{"peer no such transaction", errors.New("Failed to get transaction with id d48c4, error no such transaction ID [d48c] in index"), true},
		{"peer unavailable", errors.New("connection refused"), false},
		{"other not found", errors.New("rpc error: code = NotFound desc = something else"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ch := fabric.NewChannel(nil, nil, &failingChannel{l: &failingLedger{err: tc.err}})
			l := NewLedger(ch, "net", nil, nil)

			_, _, _, err := l.GetTransactionStatus(context.Background(), "ns", "tx")
			require.Error(t, err)
			assert.Equal(t, tc.notFound, errors.Is(err, driver.ErrTxNotFound), "%v", err)
		})
	}
}
