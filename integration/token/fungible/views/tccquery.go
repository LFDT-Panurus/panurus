/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package views

import (
	"encoding/json"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/assert"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// TCCQuery asks a node to send one read-only query to the token chaincode, as any member of the
// channel can. It is how the specs for GHSA-85qc-cwp6-89j9 play the attacker.
type TCCQuery struct {
	// TMSID selects the TMS whose chaincode is queried. Nil selects the node's default TMS.
	TMSID *token.TMSID
	// Function is the chaincode function: "queryStates" or "queryPublicParams".
	Function string
	// SetupKeyRepeats is, for queryStates, how many times the request names the setup key (the
	// key under which the public parameters are stored).
	SetupKeyRepeats int
}

// TCCQueryResult is what the node got back. A failed query is reported in Error, not as a failure
// of the view, so that the spec can assert on it.
type TCCQueryResult struct {
	RequestBytes  int
	ResponseBytes int
	Error         string
}

// TCCQueryView sends the query as a signed proposal through FSC's chaincode query API.
type TCCQueryView struct {
	*TCCQuery
}

func (v *TCCQueryView) Call(context view.Context) (any, error) {
	tms, err := token.GetManagementService(context, ServiceOpts(v.TMSID)...)
	assert.NoError(err, "failed to lookup TMS [%s]", v.TMSID)
	assert.NotNil(tms, "failed to get TMS [%s]", v.TMSID)
	tmsID := tms.ID()

	fns, err := fabric.GetFabricNetworkService(context, tmsID.Network)
	assert.NoError(err, "failed getting fabric network service [%s]", tmsID.Network)
	channel, err := fns.Channel(tmsID.Channel)
	assert.NoError(err, "failed getting channel [%s]", tmsID.Channel)

	var args []any
	switch v.Function {
	case "queryStates":
		setupKey, err := (&keys.Translator{}).CreateSetupKey()
		assert.NoError(err, "failed creating the setup key")
		raw, err := json.Marshal(repeat(setupKey, v.SetupKeyRepeats))
		assert.NoError(err, "failed marshalling the keys")
		args = append(args, raw)
	case "queryPublicParams":
	default:
		assert.True(false, "unsupported function [%s]", v.Function)
	}

	res := &TCCQueryResult{}
	for _, a := range args {
		res.RequestBytes += len(a.([]byte))
	}
	// one attempt: a retry would be a second attack query the spec did not ask for
	resp, err := channel.Chaincode(tmsID.Namespace).Query(v.Function, args...).WithNumRetries(1).Call()
	if err != nil {
		res.Error = err.Error()
	}
	res.ResponseBytes = len(resp)

	return res, nil
}

func repeat(s string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = s
	}

	return out
}

type TCCQueryViewFactory struct{}

func (f *TCCQueryViewFactory) NewView(in []byte) (view.View, error) {
	v := &TCCQueryView{TCCQuery: &TCCQuery{}}
	err := json.Unmarshal(in, v.TCCQuery)
	assert.NoError(err, "failed unmarshalling input")

	return v, nil
}
