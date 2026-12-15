/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	gocontext "context"
	"encoding/asn1"
	"encoding/json"
	"sync"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	fscview "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"

	"github.com/LFDT-Panurus/panurus/token"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
)

// registerAuditorMu serializes the get-or-create of the auditor dispatcher.
// It is process-wide, so registrations on different registries also serialize. They are rare, at startup.
var registerAuditorMu sync.Mutex

// auditorDispatcher is the single responder registered for AuditingViewInitiator.
// FSC keeps one responder per initiator, so the auditor views of all the TMSs
// of a node share this responder, and it dispatches on the TMS ID.
type auditorDispatcher struct {
	mu    sync.RWMutex
	views map[token.TMSID]view.View
}

// localAuditorView returns the auditor view registered for tmsID, for a local audit.
func localAuditorView(registry interface {
	GetResponder(initiatedBy any) (view.View, error)
}, tmsID token.TMSID) (view.View, error) {
	responder, err := registry.GetResponder(&AuditingViewInitiator{})
	if err != nil {
		return nil, err
	}
	d, ok := responder.(*auditorDispatcher)
	if !ok {
		return nil, errors.Errorf("unexpected auditor responder [%T]", responder)
	}

	return d.viewFor(tmsID)
}

// registerAuditorView adds auditView for tmsID to the dispatcher registered in registry,
// registering a new dispatcher first if there is none.
func registerAuditorView(registry interface {
	GetResponder(initiatedBy any) (view.View, error)
	RegisterResponder(responder view.View, initiatedBy any) error
}, tmsID token.TMSID, auditView view.View,
) error {
	if auditView == nil {
		return errors.New("audit view is nil")
	}
	registerAuditorMu.Lock()
	defer registerAuditorMu.Unlock()

	existing, err := registry.GetResponder(&AuditingViewInitiator{})
	switch {
	case err == nil:
		d, ok := existing.(*auditorDispatcher)
		if !ok {
			return errors.Errorf("an auditor responder [%T] is already registered and is not a dispatcher", existing)
		}
		d.add(tmsID, auditView)

		return nil
	case !errors.Is(err, fscview.ErrResponderNotFound):
		return errors.Wrap(err, "failed to look up the auditor responder")
	}
	d := &auditorDispatcher{views: map[token.TMSID]view.View{}}
	d.add(tmsID, auditView)

	return registry.RegisterResponder(d, &AuditingViewInitiator{})
}

func (d *auditorDispatcher) add(tmsID token.TMSID, v view.View) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.views[tmsID] = v
}

// viewFor returns the auditor view registered for tmsID.
// An exact match wins. Otherwise a registration whose empty fields are wildcards may match,
// so a view registered without a TMS ID serves the node's TMS. Several wildcard matches are ambiguous.
func (d *auditorDispatcher) viewFor(tmsID token.TMSID) (view.View, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if v, ok := d.views[tmsID]; ok {
		return v, nil
	}
	var found view.View
	for id, v := range d.views {
		if !matches(id, tmsID) {
			continue
		}
		if found != nil {
			return nil, errors.Errorf("several auditors match [%s]", tmsID)
		}
		found = v
	}
	if found == nil {
		return nil, errors.Errorf("no auditor registered for [%s]", tmsID)
	}

	return found, nil
}

// matches reports whether the registered ID covers id: each set field must be equal.
func matches(registered, id token.TMSID) bool {
	return (registered.Network == "" || registered.Network == id.Network) &&
		(registered.Channel == "" || registered.Channel == id.Channel) &&
		(registered.Namespace == "" || registered.Namespace == id.Namespace)
}

// Call serves a remote audit request. It reads the first message to learn the TMS ID,
// then runs the auditor view of that TMS on a session that replays the message.
func (d *auditorDispatcher) Call(context view.Context) (any, error) {
	raw, err := jsession.JSON(context).ReceiveRawWithTimeout(AuditTimeout)
	if err != nil {
		return nil, errors.Wrap(err, "failed receiving audit request")
	}
	tmsID, err := tmsIDFromAuditRequest(raw)
	if err != nil {
		return nil, err
	}
	v, err := d.viewFor(tmsID)
	if err != nil {
		return nil, err
	}

	// stop forwarding when the view returns
	ctx, cancel := gocontext.WithCancel(context.Context())
	defer cancel()

	return context.RunView(v, view.AsResponder(&replaySession{
		Session: context.Session(),
		first:   &view.Message{Payload: raw, Status: view.OK},
		done:    ctx.Done(),
	}))
}

// tmsIDFromAuditRequest extracts the TMS ID from a TypeTransaction envelope.
// It decodes the serialized transaction only, without resolving the TMS.
func tmsIDFromAuditRequest(raw []byte) (token.TMSID, error) {
	env, err := jsession.UnwrapEnvelope(raw, TypeTransaction)
	if err != nil {
		return token.TMSID{}, errors.Wrap(err, "invalid audit request")
	}
	var payload TransactionPayload
	if err := json.Unmarshal(env.Body, &payload); err != nil {
		return token.TMSID{}, errors.Wrap(err, "failed unmarshalling transaction payload")
	}
	var ser TransactionSer
	rest, err := asn1.Unmarshal(payload.Raw, &ser)
	if err != nil {
		return token.TMSID{}, errors.Wrap(err, "failed unmarshalling transaction")
	}
	if len(rest) != 0 {
		return token.TMSID{}, errors.Errorf("failed unmarshalling transaction: trailing data [%d] bytes", len(rest))
	}
	if len(ser.Network) == 0 || len(ser.Namespace) == 0 {
		return token.TMSID{}, errors.New("invalid audit request: tms id not set")
	}

	return token.TMSID{Network: ser.Network, Channel: ser.Channel, Namespace: ser.Namespace}, nil
}

// replaySession delivers first, then the messages of the wrapped session.
type replaySession struct {
	view.Session
	first *view.Message
	done  <-chan struct{}

	once sync.Once
	ch   chan *view.Message
}

// Receive returns a channel that yields the saved message and then forwards the wrapped session.
// A message forwarded after done is closed may be dropped. This is fine for a one-shot audit.
func (r *replaySession) Receive() <-chan *view.Message {
	r.once.Do(func() {
		r.ch = make(chan *view.Message, 1)
		r.ch <- r.first
		src := r.Session.Receive()
		go func() {
			defer close(r.ch)
			for {
				select {
				case <-r.done:
					return
				case m, ok := <-src:
					if !ok {
						return
					}
					select {
					case r.ch <- m:
					case <-r.done:
						return
					}
				}
			}
		}()
	})

	return r.ch
}
