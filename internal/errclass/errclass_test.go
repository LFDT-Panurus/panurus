/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package errclass_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/errclass"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	class := errors.New("invalid thing")
	other := errors.New("other class")
	detail := errclass.New(class, "nil field")
	sub := errclass.New(class, "invalid sub-thing")
	subDetail := errclass.New(sub, "bad sub field")

	require.EqualError(t, detail, "nil field")
	require.EqualError(t, subDetail, "bad sub field")

	wrapped := errors.Wrapf(detail, "input [%d]", 3)
	joined := errors.Join(errors.New("cause"), subDetail)
	for name, err := range map[string]error{"detail": detail, "wrapped": wrapped} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, err, detail)
			require.ErrorIs(t, err, class)
			require.True(t, errors.Is(err, class), "fsc (cockroachdb) errors.Is")
			require.False(t, errors.Is(err, other), "fsc (cockroachdb) errors.Is")
			require.NotErrorIs(t, err, other)
			require.NotErrorIs(t, err, sub)
		})
	}
	require.ErrorIs(t, joined, subDetail)
	require.ErrorIs(t, joined, sub)
	require.ErrorIs(t, joined, class)
	require.True(t, errors.Is(joined, class), "fsc (cockroachdb) errors.Is")

	// A class does not match its details, and details of one class do not match each other.
	require.NotErrorIs(t, class, detail)
	require.NotErrorIs(t, detail, errclass.New(class, "another detail"))
}

func TestMark(t *testing.T) {
	class := errors.New("invalid thing")
	cause := errors.New("proto: cannot parse")
	err := errors.Wrap(cause, "failed to deserialize thing")

	marked := errclass.Mark(err, class)
	require.EqualError(t, marked, "failed to deserialize thing: proto: cannot parse")
	require.ErrorIs(t, marked, class)
	require.ErrorIs(t, marked, cause)
	require.True(t, errors.Is(marked, class), "fsc (cockroachdb) errors.Is")
	require.True(t, errors.Is(marked, cause), "fsc (cockroachdb) errors.Is")
	require.True(t, errors.Is(errors.Wrap(marked, "outer"), class), "fsc (cockroachdb) errors.Is")
	require.ErrorIs(t, errors.Wrap(marked, "outer"), class)

	require.NoError(t, errclass.Mark(nil, class))
	detail := errclass.New(class, "nil field")
	require.Same(t, detail, errclass.Mark(detail, class), "already in class")
	wrapped := errors.Wrap(detail, "input [0]")
	require.Same(t, wrapped, errclass.Mark(wrapped, class), "already in class")
}
