/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package token provides token stream operations for filtering, aggregating, and querying token collections.
package token

import (
	"context"
	"fmt"
	"math/big"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/token"
)

type QueryService interface {
	IsMine(ctx context.Context, id *token.ID) (bool, error)
}

// Output models the output of a token action
type Output struct {
	token.Token
	// ActionType is the kind of the action that created this output. Issue and
	// transfer actions are numbered independently, so ActionIndex identifies an
	// action only together with this field (see ActionIndex).
	ActionType request.ActionType
	// ActionIndex is the index of the action that created this output within the
	// actions of its own kind: the issue actions of a request are numbered
	// 0..n-1 and its transfer actions 0..m-1, so an issue action and a transfer
	// action of the same request can share an index. Pair it with ActionType to
	// name one action.
	ActionIndex int
	// Index is the absolute position of this output in the token request
	Index uint64
	// Owner is the identity of the owner of this output
	Owner Identity
	// OwnerAuditInfo contains the audit information of the output's owner
	OwnerAuditInfo []byte
	// EnrollmentID is the enrollment ID of the owner of this output
	EnrollmentID string
	// RevocationHandler is the revocation handler of the owner of this output
	RevocationHandler string
	// Type is the type of token
	Type token.Type
	// Quantity is the quantity of tokens
	Quantity token.Quantity
	// LedgerOutput contains the output as it appears on the ledger
	LedgerOutput []byte
	// LedgerOutputFormat is the output type
	LedgerOutputFormat token.Format
	// LedgerOutputMetadata is the metadata of the output
	LedgerOutputMetadata []byte
	// Issuer is the identity of the issuer of this output, if any
	Issuer driver.Identity
}

func (o Output) ID(anchor RequestAnchor) *token.ID {
	return &token.ID{TxId: string(anchor), Index: o.Index}
}

// OutputStream models a stream over a set of outputs (Output).
type OutputStream struct {
	Precision uint64
	outputs   []*Output
}

// NewOutputStream creates a new OutputStream for the passed outputs and Precision.
func NewOutputStream(outputs []*Output, precision uint64) *OutputStream {
	return &OutputStream{outputs: outputs, Precision: precision}
}

// Filter filters the OutputStream to only include outputs that match the passed predicate.
func (o *OutputStream) Filter(f func(t *Output) bool) *OutputStream {
	var filtered []*Output
	for _, output := range o.outputs {
		if f(output) {
			filtered = append(filtered, output)
		}
	}

	return &OutputStream{outputs: filtered, Precision: o.Precision}
}

// ByRecipient filters the OutputStream to only include outputs that match the passed recipient.
func (o *OutputStream) ByRecipient(id Identity) *OutputStream {
	return o.Filter(func(t *Output) bool {
		return id.Equal(t.Owner)
	})
}

// ByType filters the OutputStream to only include outputs that match the passed type.
func (o *OutputStream) ByType(typ token.Type) *OutputStream {
	return o.Filter(func(t *Output) bool {
		return t.Type == typ
	})
}

// UniquePerOutput returns a stream keeping, for each (Index, EnrollmentID)
// pair, only the first output, so amount aggregation counts a composite
// owner's members once. Identity consumers use the full stream instead.
func (o *OutputStream) UniquePerOutput() *OutputStream {
	type key struct {
		index uint64
		eID   string
	}
	seen := map[key]bool{}

	return o.Filter(func(t *Output) bool {
		k := key{index: t.Index, eID: t.EnrollmentID}
		if seen[k] {
			return false
		}
		seen[k] = true

		return true
	})
}

// IsRedeem returns true if this output is a redeem, i.e., it has no owner.
func (o *Output) IsRedeem() bool {
	return len(o.Owner) == 0
}

// ByRedeem filters the OutputStream to only include outputs that are redeems.
func (o *OutputStream) ByRedeem() *OutputStream {
	return o.Filter(func(t *Output) bool {
		return t.IsRedeem()
	})
}

// Issuers returns the distinct issuer identities of the outputs in the OutputStream.
func (o *OutputStream) Issuers() []driver.Identity {
	duplicates := map[string]any{}
	var issuers []driver.Identity
	for _, output := range o.outputs {
		if output.Issuer.IsNone() {
			continue
		}
		key := output.Issuer.UniqueID()
		if _, ok := duplicates[key]; !ok {
			issuers = append(issuers, output.Issuer)
			duplicates[key] = true
		}
	}

	return issuers
}

// Outputs returns the outputs of the OutputStream.
func (o *OutputStream) Outputs() []*Output {
	return o.outputs
}

// Count returns the number of outputs in the OutputStream.
func (o *OutputStream) Count() int {
	return len(o.outputs)
}

// Sum returns the sum of the quantity of all outputs in the OutputStream.
func (o *OutputStream) Sum() *big.Int {
	sum := big.NewInt(0)
	for _, input := range o.outputs {
		sum = sum.Add(sum, input.Quantity.ToBigInt())
	}

	return sum
}

// At returns the output at the passed index.
func (o *OutputStream) At(i int) *Output {
	return o.outputs[i]
}

// ByEnrollmentID filters to only include outputs that match the passed enrollment ID.
func (o *OutputStream) ByEnrollmentID(id string) *OutputStream {
	return o.Filter(func(t *Output) bool {
		return t.EnrollmentID == id
	})
}

// EnrollmentIDs returns the enrollment IDs of the outputs in the OutputStream.
func (o *OutputStream) EnrollmentIDs() []string {
	duplicates := map[string]any{}
	var eIDs []string
	for _, output := range o.outputs {
		if len(output.EnrollmentID) == 0 {
			continue
		}
		if _, ok := duplicates[output.EnrollmentID]; !ok {
			eIDs = append(eIDs, output.EnrollmentID)
			duplicates[output.EnrollmentID] = true
		}
	}

	return eIDs
}

// TokenTypes returns the token types of the outputs in the OutputStream.
func (o *OutputStream) TokenTypes() []token.Type {
	duplicates := map[token.Type]any{}
	var types []token.Type
	for _, output := range o.outputs {
		if _, ok := duplicates[output.Type]; !ok {
			types = append(types, output.Type)
			duplicates[output.Type] = true
		}
	}

	return types
}

// RevocationHandles returns the Revocation Handles of the owners of the outputs.
// It might be empty, if not available.
func (o *OutputStream) RevocationHandles() []string {
	duplicates := map[string]any{}
	var rIDs []string
	for _, output := range o.outputs {
		rh := output.RevocationHandler
		if len(rh) == 0 {
			continue
		}
		_, ok := duplicates[rh]
		if !ok {
			rIDs = append(rIDs, rh)
			duplicates[rh] = true
		}
	}

	return rIDs
}

// String returns a string representation of the input stream
func (o *OutputStream) String() string {
	return fmt.Sprintf("[%v]", o.outputs)
}

// Input models an input of a token action
type Input struct {
	// ActionType is the kind of the action that spends this input. As for an
	// Output, it is what makes ActionIndex name a single action.
	ActionType request.ActionType
	// ActionIndex is the index of the action that spends this input among the
	// actions of its own kind; see Output.ActionIndex.
	ActionIndex int
	// Index is the position of this input within its action; it takes part in
	// deduplication only on inputs built through NewInput
	Index             int
	Id                *token.ID
	Owner             Identity
	OwnerAuditInfo    []byte
	EnrollmentID      string
	RevocationHandler string
	Type              token.Type
	Quantity          token.Quantity

	// positionKnown records that (ActionIndex, Index) was set deliberately —
	// NewInput stamps it — so UniquePerInput never collapses literal-built
	// inputs on their zero-valued position
	positionKnown bool
}

// NewInput returns an Input positioned within its action, which is the action
// of kind actionType at actionIndex. The position stands in for the token ID
// during deduplication when the metadata has the token ID filtered out (see
// UniquePerInput), so inputs are built through here; an input built as a
// literal keeps no position and never collapses on it.
func NewInput(actionType request.ActionType, actionIndex, index int, id *token.ID) *Input {
	return &Input{ActionType: actionType, ActionIndex: actionIndex, Index: index, Id: id, positionKnown: true}
}

// InputStream models a stream over a set of inputs (Input).
type InputStream struct {
	qs        QueryService
	inputs    []*Input
	precision uint64
}

// NewInputStream creates a new InputStream for the passed inputs and query service.
func NewInputStream(qs QueryService, inputs []*Input, precision uint64) *InputStream {
	return &InputStream{qs: qs, inputs: inputs, precision: precision}
}

// Filter returns a new InputStream with only the inputs that satisfy the predicate
func (is *InputStream) Filter(f func(t *Input) bool) *InputStream {
	var filtered []*Input
	for _, item := range is.inputs {
		if f(item) {
			filtered = append(filtered, item)
		}
	}

	return &InputStream{inputs: filtered, precision: is.precision}
}

// Count returns the number of inputs in the stream
func (is *InputStream) Count() int {
	return len(is.inputs)
}

// Owners returns a list of identities that own the tokens in the stream
func (is *InputStream) Owners() *OwnerStream {
	ownerMap := map[string]bool{}
	var owners []string
	for _, input := range is.inputs {
		_, ok := ownerMap[input.Owner.UniqueID()]
		if ok {
			continue
		}
		ownerMap[input.Owner.UniqueID()] = true
		owners = append(owners, input.Owner.UniqueID())
	}

	return &OwnerStream{owners: owners}
}

// IsAnyMine returns true if any of the inputs are mine
func (is *InputStream) IsAnyMine(ctx context.Context) (bool, error) {
	for _, input := range is.inputs {
		mine, err := is.qs.IsMine(ctx, input.Id)
		if err != nil {
			return false, fmt.Errorf("failed to query the vault: %w", err)
		}
		if mine {
			return true, nil
		}
	}

	return false, nil
}

// String returns a string representation of the input stream
func (is *InputStream) String() string {
	return fmt.Sprintf("[%v]", is.inputs)
}

// At returns the input at the given index.
func (is *InputStream) At(i int) *Input {
	return is.inputs[i]
}

// IDs returns the IDs of the inputs.
func (is *InputStream) IDs() []*token.ID {
	var res []*token.ID
	for _, input := range is.inputs {
		res = append(res, input.Id)
	}

	return res
}

// EnrollmentIDs returns the enrollment IDs of the owners of the inputs.
// It might be empty, if not available.
func (is *InputStream) EnrollmentIDs() []string {
	duplicates := map[string]any{}
	var eIDs []string
	for _, input := range is.inputs {
		if len(input.EnrollmentID) == 0 {
			continue
		}

		_, ok := duplicates[input.EnrollmentID]
		if !ok {
			eIDs = append(eIDs, input.EnrollmentID)
			duplicates[input.EnrollmentID] = true
		}
	}

	return eIDs
}

// RevocationHandles returns the Revocation Handles of the owners of the inputs.
// It might be empty, if not available.
func (is *InputStream) RevocationHandles() []string {
	duplicates := map[string]any{}
	var rIDs []string
	for _, input := range is.inputs {
		rh := input.RevocationHandler
		if len(rh) == 0 {
			continue
		}
		_, ok := duplicates[rh]
		if !ok {
			rIDs = append(rIDs, rh)
			duplicates[rh] = true
		}
	}

	return rIDs
}

// TokenTypes returns the token types of the inputs.
func (is *InputStream) TokenTypes() []token.Type {
	duplicates := map[token.Type]any{}
	var types []token.Type
	for _, input := range is.inputs {
		_, ok := duplicates[input.Type]
		if !ok {
			types = append(types, input.Type)
			duplicates[input.Type] = true
		}
	}

	return types
}

// ByEnrollmentID filters by enrollment ID.
func (is *InputStream) ByEnrollmentID(id string) *InputStream {
	return is.Filter(func(t *Input) bool {
		return t.EnrollmentID == id
	})
}

// ByType filters by token type.
func (is *InputStream) ByType(tokenType token.Type) *InputStream {
	return is.Filter(func(t *Input) bool {
		return t.Type == tokenType
	})
}

// UniquePerInput returns a stream keeping, for each spent token and
// EnrollmentID, only the first input, so amount aggregation counts a
// composite owner's members once. The token is identified by its token ID,
// or by its position within its action when the token ID has been filtered
// out of the metadata. That position is (ActionType, ActionIndex, Index), not
// (ActionIndex, Index): issue and transfer actions are numbered
// independently, so an issue input and a transfer input can share an index.
// The position counts only for inputs built through NewInput: a literal-built
// input without a token ID is kept as it stands, never collapsed on a
// position nobody set. Identity consumers use the full stream instead.
func (is *InputStream) UniquePerInput() *InputStream {
	type idKey struct {
		id  token.ID
		eID string
	}
	type posKey struct {
		actionType  request.ActionType
		actionIndex int
		index       int
		eID         string
	}
	seenByID := map[idKey]bool{}
	seenByPos := map[posKey]bool{}

	return is.Filter(func(t *Input) bool {
		if t.Id != nil {
			k := idKey{id: *t.Id, eID: t.EnrollmentID}
			if seenByID[k] {
				return false
			}
			seenByID[k] = true

			return true
		}
		if !t.positionKnown {
			return true
		}
		k := posKey{actionType: t.ActionType, actionIndex: t.ActionIndex, index: t.Index, eID: t.EnrollmentID}
		if seenByPos[k] {
			return false
		}
		seenByPos[k] = true

		return true
	})
}

// Sum returns the sum of the quantities of the inputs.
func (is *InputStream) Sum() *big.Int {
	sum := big.NewInt(0)
	for _, input := range is.inputs {
		sum = sum.Add(sum, input.Quantity.ToBigInt())
	}

	return sum
}

// Inputs returns the inputs in this InputStream.
func (is *InputStream) Inputs() []*Input {
	return is.inputs
}

type OwnerStream struct {
	owners []string
}

func NewOwnerStream(owners []string) *OwnerStream {
	return &OwnerStream{owners: owners}
}

func (s *OwnerStream) Count() int {
	return len(s.owners)
}
