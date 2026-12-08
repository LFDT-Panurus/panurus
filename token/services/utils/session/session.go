/*
Copyright IBM Corp. All Rights Reserved.
SPDX-License-Identifier: Apache-2.0
*/

package session

//go:generate counterfeiter -o ../../../../internal/mock/token/services/utils/session/mock/session.go -fake-name Session . Session
//go:generate counterfeiter -o ../../../../internal/mock/token/services/utils/session/mock/marshaller.go -fake-name Marshaller . Marshaller

import (
	"context"
	"time"

	panuruslogging "github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/logging"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	fscsession "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/comm/session"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

const DefaultReceiveTimeout = 10 * time.Second

// ErrTimeout is returned when a session receive operation times out.
var ErrTimeout = errors.New("session timeout")

// ErrNilMessage is returned when a nil message is received.
var ErrNilMessage = errors.New("received message is nil")

// ErrContextDone is returned when the context is done.
var ErrContextDone = errors.New("context done")

var logger = panuruslogging.MustGetLogger()

type Session = view.Session

// Marshaller is a generic interface for marshalling and unmarshalling data.
type Marshaller interface {
	Marshal(v any) ([]byte, error)
	Unmarshal(data []byte, v any) error
}

type S struct {
	s Session
	//nolint:containedctx // default context for the Receive/Send convenience wrappers; explicit *WithContext variants exist alongside
	ctx        context.Context
	marshaller Marshaller
}

func New(s Session, ctx context.Context, m Marshaller) *S {
	logger.DebugfContext(ctx, "Open session to [%s]", logging.Eval(s.Info))

	return &S{s: s, ctx: ctx, marshaller: m}
}

func (j *S) Receive(state any) error {
	return j.ReceiveWithTimeout(state, DefaultReceiveTimeout)
}

func (j *S) ReceiveWithTimeout(state any, d time.Duration) error {
	raw, err := j.ReceiveRawWithTimeout(d)
	if err != nil {
		return err
	}

	err = j.marshaller.Unmarshal(raw, state)
	if err != nil {
		return errors.Wrapf(err, "failed unmarshalling state, len [%d]", len(raw))
	}

	return nil
}

func (j *S) ReceiveRaw() ([]byte, error) {
	return j.ReceiveRawWithTimeout(DefaultReceiveTimeout)
}

func (j *S) ReceiveRawWithTimeout(d time.Duration) ([]byte, error) {
	timeout := time.NewTimer(d)
	defer timeout.Stop()

	logger.DebugfContext(j.ctx, "Wait to receive")
	ch := j.s.Receive()
	select {
	case msg := <-ch:
		if msg == nil {
			logger.ErrorfContext(j.ctx, "Received nil message")

			return nil, ErrNilMessage
		}
		if msg.Status == view.ERROR {
			logger.ErrorfContext(j.ctx, "Received error message")

			return nil, fscsession.RejectionError(msg)
		}
		logger.DebugfContext(j.ctx, "session, received message [%s]", logging.SHA256Base64(msg.Payload))

		return msg.Payload, nil
	case <-timeout.C:
		logger.ErrorfContext(j.ctx, "timeout reached")

		return nil, errors.Join(errors.Errorf("time out reached on session [%s]", j.Info().ID), ErrTimeout)
	case <-j.ctx.Done():
		logger.ErrorfContext(j.ctx, "ctx done: %v", j.ctx.Err())

		// Keep the context error and its cause, so that errors.Is(err, context.Canceled) and
		// errors.Is(err, context.Cause(ctx)) hold.
		err := errors.Join(errors.Wrap(j.ctx.Err(), "ctx done"), ErrContextDone)
		if cause := context.Cause(j.ctx); cause != nil && !errors.Is(j.ctx.Err(), cause) {
			err = errors.Join(err, cause)
		}

		return nil, err
	}
}

func (j *S) Send(state any) error {
	return j.SendWithContext(j.ctx, state)
}

func (j *S) SendWithContext(ctx context.Context, state any) error {
	v, err := j.marshaller.Marshal(state)
	if err != nil {
		return err
	}

	logger.DebugfContext(ctx, "session, send message [%s]", logging.SHA256Base64(v))

	return j.s.Send(ctx, v)
}

func (j *S) SendRaw(ctx context.Context, raw []byte) error {
	logger.DebugfContext(ctx, "session, send raw message [%s]", logging.SHA256Base64(raw))

	return j.s.Send(ctx, raw)
}

func (j *S) SendError(err string) error {
	return j.SendErrorWithContext(j.ctx, err)
}

func (j *S) SendErrorWithContext(ctx context.Context, err string) error {
	logger.ErrorfContext(ctx, "session, send error: %w", err)

	return j.s.SendError(ctx, []byte(err))
}

func (j *S) Session() Session {
	return j.s
}

func (j *S) Info() view.SessionInfo {
	return j.s.Info()
}
