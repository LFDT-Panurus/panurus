/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	gocontext "context"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// Test hooks for the external test package.
var (
	RegisterAuditorViewForTest   = registerAuditorView
	LocalAuditorViewForTest      = localAuditorView
	TMSIDFromAuditRequestForTest = tmsIDFromAuditRequest
)

// NewAuditorDispatcherForTest returns an auditor dispatcher serving the given views.
func NewAuditorDispatcherForTest(views map[token.TMSID]view.View) view.View {
	return &auditorDispatcher{views: views}
}

// NewReplaySessionForTest returns a session that yields first, then the messages of s.
func NewReplaySessionForTest(s view.Session, first *view.Message, ctx gocontext.Context) view.Session {
	return &replaySession{Session: s, first: first, done: ctx.Done()}
}
