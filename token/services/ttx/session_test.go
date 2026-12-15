/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// This file tests session.go which provides local bidirectional channels
// for simulating sessions between views running in the same process.
package ttx_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	utilsession "github.com/LFDT-Panurus/panurus/token/services/utils/session"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// contextKey is a custom type for context keys to avoid collisions
type contextKey string

const (
	testKey      contextKey = "key"
	testErrorKey contextKey = "error-key"
)

// TestNewLocalBidirectionalChannel_Success verifies successful creation of a bidirectional channel.
func TestNewLocalBidirectionalChannel_Success(t *testing.T) {
	ctx := t.Context()
	caller := "test-caller"
	contextID := "test-context-id"
	endpoint := "test-endpoint"
	pkid := []byte("test-pkid")

	channel, err := ttx.NewLocalBidirectionalChannel(ctx, caller, contextID, endpoint, pkid)

	require.NoError(t, err)
	require.NotNil(t, channel)
	assert.NotNil(t, channel.LeftSession())
	assert.NotNil(t, channel.RightSession())
}

// TestNewLocalBidirectionalChannel_SessionInfo verifies session info is properly set.
func TestNewLocalBidirectionalChannel_SessionInfo(t *testing.T) {
	ctx := t.Context()
	caller := "test-caller"
	contextID := "test-context-id"
	endpoint := "test-endpoint"
	pkid := []byte("test-pkid")

	channel, err := ttx.NewLocalBidirectionalChannel(ctx, caller, contextID, endpoint, pkid)
	require.NoError(t, err)

	leftInfo := channel.LeftSession().Info()
	rightInfo := channel.RightSession().Info()

	// Both sessions should have the same session ID
	assert.Equal(t, leftInfo.ID, rightInfo.ID)
	assert.NotEmpty(t, leftInfo.ID)

	// Both should have the same endpoint info
	assert.Equal(t, endpoint, leftInfo.RemoteEndpoint)
	assert.Equal(t, endpoint, rightInfo.RemoteEndpoint)
	assert.Equal(t, pkid, leftInfo.RemotePKID)
	assert.Equal(t, pkid, rightInfo.RemotePKID)

	// Both should not be closed initially
	assert.False(t, leftInfo.Closed)
	assert.False(t, rightInfo.Closed)
}

// TestLocalBidirectionalChannel_SendReceive verifies basic send/receive functionality.
func TestLocalBidirectionalChannel_SendReceive(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	// Send from left to right
	payload := []byte("test-payload")
	err = leftSession.Send(ctx, payload)
	require.NoError(t, err)

	// Receive on right
	select {
	case msg := <-rightSession.Receive():
		assert.Equal(t, payload, msg.Payload)
		assert.Equal(t, int32(view.OK), msg.Status)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for message")
	}
}

// TestLocalBidirectionalChannel_BidirectionalCommunication verifies two-way communication.
func TestLocalBidirectionalChannel_BidirectionalCommunication(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	// Send from left to right
	leftPayload := []byte("left-to-right")
	err = leftSession.Send(ctx, leftPayload)
	require.NoError(t, err)

	// Receive on right
	select {
	case msg := <-rightSession.Receive():
		assert.Equal(t, leftPayload, msg.Payload)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for left-to-right message")
	}

	// Send from right to left
	rightPayload := []byte("right-to-left")
	err = rightSession.Send(ctx, rightPayload)
	require.NoError(t, err)

	// Receive on left
	select {
	case msg := <-leftSession.Receive():
		assert.Equal(t, rightPayload, msg.Payload)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for right-to-left message")
	}
}

// TestLocalBidirectionalChannel_SendPropagatesContext verifies the context passed to
// Send is propagated to the received message.
func TestLocalBidirectionalChannel_SendPropagatesContext(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	payload := []byte("test-payload")
	sendCtx := context.WithValue(ctx, testKey, "value")
	err = leftSession.Send(sendCtx, payload)
	require.NoError(t, err)

	select {
	case msg := <-rightSession.Receive():
		assert.Equal(t, payload, msg.Payload)
		assert.Equal(t, int32(view.OK), msg.Status)
		assert.NotNil(t, msg.Ctx)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for message")
	}
}

// TestLocalBidirectionalChannel_SendError verifies error message sending.
func TestLocalBidirectionalChannel_SendError(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	errorPayload := []byte("error-message")
	err = leftSession.SendError(ctx, errorPayload)
	require.NoError(t, err)

	select {
	case msg := <-rightSession.Receive():
		assert.Equal(t, errorPayload, msg.Payload)
		assert.Equal(t, int32(view.ERROR), msg.Status)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for error message")
	}
}

// TestLocalBidirectionalChannel_SendErrorPropagatesContext verifies the context passed
// to SendError is propagated to the received message.
func TestLocalBidirectionalChannel_SendErrorPropagatesContext(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	errorPayload := []byte("error-with-context")
	sendCtx := context.WithValue(ctx, testErrorKey, "error-value")
	err = leftSession.SendError(sendCtx, errorPayload)
	require.NoError(t, err)

	select {
	case msg := <-rightSession.Receive():
		assert.Equal(t, errorPayload, msg.Payload)
		assert.Equal(t, int32(view.ERROR), msg.Status)
		assert.NotNil(t, msg.Ctx)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for error message")
	}
}

// TestLocalBidirectionalChannel_MultipleMessages verifies multiple message exchange.
func TestLocalBidirectionalChannel_MultipleMessages(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	// Send multiple messages from left to right
	messages := [][]byte{
		[]byte("message-1"),
		[]byte("message-2"),
		[]byte("message-3"),
	}

	for _, msg := range messages {
		err = leftSession.Send(ctx, msg)
		require.NoError(t, err)
	}

	// Receive all messages on right
	for i, expectedMsg := range messages {
		select {
		case msg := <-rightSession.Receive():
			assert.Equal(t, expectedMsg, msg.Payload, "message %d mismatch", i)
		case <-time.After(time.Second):
			t.Fatalf("timeout waiting for message %d", i)
		}
	}
}

// TestLocalBidirectionalChannel_Close verifies session closure.
func TestLocalBidirectionalChannel_Close(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()

	// Verify session is not closed initially
	assert.False(t, leftSession.Info().Closed)

	// Close the session
	leftSession.Close()

	// Verify session is closed
	assert.True(t, leftSession.Info().Closed)
}

// TestLocalBidirectionalChannel_SendAfterClose verifies error when sending after close.
func TestLocalBidirectionalChannel_SendAfterClose(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()

	// Close the session
	leftSession.Close()

	// Try to send after close
	err = leftSession.Send(ctx, []byte("test"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "session is closed")
}

// TestLocalBidirectionalChannel_ReceiveAfterClose verifies a receive started after
// the close returns a nil message immediately instead of blocking.
func TestLocalBidirectionalChannel_ReceiveAfterClose(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()

	// Close the session
	leftSession.Close()

	// Try to receive after close
	select {
	case msg := <-leftSession.Receive():
		assert.Nil(t, msg, "a receive on a closed session should yield a nil message")
	case <-time.After(time.Second):
		t.Fatal("timeout: a receive on a closed session must not block")
	}
}

// TestLocalBidirectionalChannel_MessageFields verifies all message fields are set correctly.
func TestLocalBidirectionalChannel_MessageFields(t *testing.T) {
	ctx := t.Context()
	caller := "test-caller"
	contextID := "test-context-id"
	endpoint := "test-endpoint"
	pkid := []byte("test-pkid")

	channel, err := ttx.NewLocalBidirectionalChannel(ctx, caller, contextID, endpoint, pkid)
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	payload := []byte("test-payload")
	err = leftSession.Send(ctx, payload)
	require.NoError(t, err)

	select {
	case msg := <-rightSession.Receive():
		assert.Equal(t, payload, msg.Payload)
		assert.Equal(t, leftSession.Info().ID, msg.SessionID)
		assert.Equal(t, contextID, msg.ContextID)
		assert.Equal(t, caller, msg.Caller)
		assert.Equal(t, endpoint, msg.FromEndpoint)
		assert.Equal(t, pkid, msg.FromPKID)
		assert.Equal(t, int32(view.OK), msg.Status)
		assert.NotNil(t, msg.Ctx)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for message")
	}
}

// TestLocalBidirectionalChannel_EmptyPayload verifies empty payload handling.
func TestLocalBidirectionalChannel_EmptyPayload(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	// Send empty payload
	err = leftSession.Send(ctx, []byte{})
	require.NoError(t, err)

	select {
	case msg := <-rightSession.Receive():
		assert.Empty(t, msg.Payload)
		assert.Equal(t, int32(view.OK), msg.Status)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for message")
	}
}

// TestLocalBidirectionalChannel_NilPayload verifies nil payload handling.
func TestLocalBidirectionalChannel_NilPayload(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	// Send nil payload
	err = leftSession.Send(ctx, nil)
	require.NoError(t, err)

	select {
	case msg := <-rightSession.Receive():
		assert.Nil(t, msg.Payload)
		assert.Equal(t, int32(view.OK), msg.Status)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for message")
	}
}

// TestLocalBidirectionalChannel_LargePayload verifies large payload handling.
func TestLocalBidirectionalChannel_LargePayload(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	// Send large payload (1MB)
	largePayload := make([]byte, 1024*1024)
	for i := range largePayload {
		largePayload[i] = byte(i % 256)
	}

	err = leftSession.Send(ctx, largePayload)
	require.NoError(t, err)

	select {
	case msg := <-rightSession.Receive():
		assert.Equal(t, largePayload, msg.Payload)
		assert.Equal(t, int32(view.OK), msg.Status)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for large message")
	}
}

// TestLocalBidirectionalChannel_ConcurrentSend verifies concurrent sending.
func TestLocalBidirectionalChannel_ConcurrentSend(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	numMessages := 10
	done := make(chan bool)

	// Send messages concurrently
	go func() {
		for i := range numMessages {
			payload := []byte{byte(i)}
			err := leftSession.Send(ctx, payload)
			assert.NoError(t, err)
		}
		done <- true
	}()

	// Receive all messages
	received := 0
	timeout := time.After(2 * time.Second)
	for received < numMessages {
		select {
		case <-rightSession.Receive():
			received++
		case <-timeout:
			t.Fatalf("timeout: received %d/%d messages", received, numMessages)
		}
	}

	<-done
	assert.Equal(t, numMessages, received)
}

// TestLocalBidirectionalChannel_UniqueSessionIDs verifies each channel gets unique session ID.
func TestLocalBidirectionalChannel_UniqueSessionIDs(t *testing.T) {
	ctx := t.Context()

	channel1, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	channel2, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	id1 := channel1.LeftSession().Info().ID
	id2 := channel2.LeftSession().Info().ID

	assert.NotEqual(t, id1, id2, "session IDs should be unique")
}

// TestLocalBidirectionalChannel_CloseIsIdempotent verifies that closing a session twice does not panic.
func TestLocalBidirectionalChannel_CloseIsIdempotent(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()

	assert.NotPanics(t, func() {
		leftSession.Close()
		leftSession.Close()
	})
	assert.True(t, leftSession.Info().Closed)
}

// TestLocalBidirectionalChannel_CloseEndsConversationForPeer verifies that closing one
// side ends the conversation for the peer too, so the peer reports the session closed
// and its sends fail instead of being dropped into a channel nobody drains.
func TestLocalBidirectionalChannel_CloseEndsConversationForPeer(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	leftSession.Close()

	assert.True(t, rightSession.Info().Closed, "closing one side must close the other")
	assert.NotPanics(t, func() {
		err := rightSession.Send(ctx, []byte("after-peer-close"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "session is closed")
	})
}

// TestLocalBidirectionalChannel_CloseUnblocksPeerReceive verifies that Close releases a peer blocked on Receive.
func TestLocalBidirectionalChannel_CloseUnblocksPeerReceive(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	received := make(chan *view.Message, 1)
	go func() {
		received <- <-rightSession.Receive()
	}()

	leftSession.Close()

	select {
	case msg := <-received:
		assert.Nil(t, msg, "a receive on a closed peer channel should yield a nil message")
	case <-time.After(time.Second):
		t.Fatal("timeout: Close did not unblock the peer's Receive")
	}
}

// TestLocalBidirectionalChannel_BufferedMessagesSurviveClose verifies that already sent messages are still delivered after close.
func TestLocalBidirectionalChannel_BufferedMessagesSurviveClose(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	require.NoError(t, leftSession.Send(ctx, []byte("buffered-1")))
	require.NoError(t, leftSession.Send(ctx, []byte("buffered-2")))

	receive := rightSession.Receive()
	leftSession.Close()

	for _, expected := range []string{"buffered-1", "buffered-2"} {
		select {
		case msg := <-receive:
			require.NotNil(t, msg, "buffered message should survive the close")
			assert.Equal(t, []byte(expected), msg.Payload)
		case <-time.After(time.Second):
			t.Fatalf("timeout waiting for buffered message %s", expected)
		}
	}
}

// TestLocalBidirectionalChannel_SendFullBufferContextDone verifies that a send blocked on a full buffer gives up when its context is done.
func TestLocalBidirectionalChannel_SendFullBufferContextDone(t *testing.T) {
	channel, err := ttx.NewLocalBidirectionalChannel(t.Context(), "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()

	// Fill the buffer; nothing reads from the right side.
	sendCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for i := range 10 {
		require.NoError(t, leftSession.Send(sendCtx, []byte{byte(i)}))
	}

	sendErr := make(chan error, 1)
	go func() {
		sendErr <- leftSession.Send(sendCtx, []byte("overflow"))
	}()

	// The send is blocked on the full buffer until the context is cancelled.
	select {
	case err := <-sendErr:
		t.Fatalf("send returned before the buffer drained or the context was cancelled: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	cancel()

	select {
	case err := <-sendErr:
		require.Error(t, err)
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("timeout: send did not return after its context was cancelled")
	}
}

// TestLocalBidirectionalChannel_ConcurrentSendAndClose verifies that Close racing with concurrent sends neither panics nor races.
func TestLocalBidirectionalChannel_ConcurrentSendAndClose(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	// Drain the peer so senders are never blocked on a full buffer.
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for range rightSession.Receive() {
		}
	}()

	// Let the senders get going first, so the close lands while sends are in flight.
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			for range 2000 {
				if err := leftSession.Send(ctx, []byte("concurrent")); err != nil {
					assert.Contains(t, err.Error(), "session is closed")
				}
			}
		})
	}

	wg.Go(func() {
		<-start
		time.Sleep(time.Millisecond)
		leftSession.Close()
	})

	close(start)
	wg.Wait()
	<-drained

	assert.True(t, leftSession.Info().Closed)
	// A further close must still be safe once the racing sends are done.
	assert.NotPanics(t, leftSession.Close)
}

// TestLocalBidirectionalChannel_ConcurrentInfoAndClose verifies that reading Info while another goroutine closes is race free.
func TestLocalBidirectionalChannel_ConcurrentInfoAndClose(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				_ = leftSession.Info()
				_ = leftSession.Receive()
			}
		})
	}

	wg.Go(func() {
		leftSession.Close()
	})

	wg.Wait()
	assert.True(t, leftSession.Info().Closed)
}

// TestLocalBidirectionalChannel_CloseWithSenderBlockedOnFullBuffer verifies that Close
// neither blocks behind a sender parked on a full buffer nor leaves that sender parked.
func TestLocalBidirectionalChannel_CloseWithSenderBlockedOnFullBuffer(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()

	// Fill the buffer; nothing reads the right side.
	for range 10 {
		require.NoError(t, leftSession.Send(ctx, []byte("fill")))
	}

	sendErr := make(chan error, 1)
	go func() {
		sendErr <- leftSession.Send(ctx, []byte("parks here"))
	}()

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		leftSession.Close()
	}()

	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("timeout: Close blocked behind a sender parked on a full buffer")
	}

	// The parked sender must be released too.
	select {
	case err := <-sendErr:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "session is closed")
	case <-time.After(2 * time.Second):
		t.Fatal("timeout: the sender parked on a full buffer was not released by Close")
	}
}

// TestLocalBidirectionalChannel_CloseUnblocksOwnReceive verifies that Close releases a
// goroutine parked on the receive channel of the very session being closed, and not
// only the peer's.
func TestLocalBidirectionalChannel_CloseUnblocksOwnReceive(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()

	received := make(chan *view.Message, 1)
	go func() {
		received <- <-leftSession.Receive()
	}()

	leftSession.Close()

	select {
	case msg := <-received:
		assert.Nil(t, msg, "a receive on a closed session should yield a nil message")
	case <-time.After(time.Second):
		t.Fatal("timeout: Close did not unblock a receive on the closed session itself")
	}
}

// TestLocalBidirectionalChannel_ConcurrentCloseBothSides verifies that both ends closing
// concurrently is race free and closes each message channel exactly once.
func TestLocalBidirectionalChannel_ConcurrentCloseBothSides(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	assert.NotPanics(t, func() {
		var wg sync.WaitGroup
		for _, session := range []view.Session{leftSession, rightSession, leftSession, rightSession} {
			wg.Go(func() {
				session.Close()
			})
		}
		wg.Wait()
	})
	assert.True(t, leftSession.Info().Closed)
	assert.True(t, rightSession.Info().Closed)

	// Every Close has returned, so both message channels are closed.
	for _, receive := range []<-chan *view.Message{leftSession.Receive(), rightSession.Receive()} {
		select {
		case msg := <-receive:
			assert.Nil(t, msg)
		default:
			t.Fatal("Close returned before the message channels were closed")
		}
	}
}

// TestLocalBidirectionalChannel_CloseEndsReceiveWithTimeout verifies the caller-visible
// effect of the close on the session helper used by the views: a receive with a long
// timeout returns right away once the session is closed, instead of waiting the timeout
// out (ReceiveTransactionView defaults to 4 minutes).
func TestLocalBidirectionalChannel_CloseEndsReceiveWithTimeout(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	helper := utilsession.New(leftSession, ctx, jsession.JSONMarshaller{})

	// The session is closed locally while its own receive is already parked on the
	// channel, which is what cleanupSessions does on the endorsement error paths.
	go func() {
		time.Sleep(10 * time.Millisecond)
		leftSession.Close()
	}()

	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := helper.ReceiveRawWithTimeout(4 * time.Minute)
		done <- err
	}()

	select {
	case err := <-done:
		require.ErrorIs(t, err, utilsession.ErrNilMessage)
		assert.Less(t, time.Since(start), 5*time.Second, "the receive should return on the close, not on its timeout")
	case <-time.After(5 * time.Second):
		t.Fatal("timeout: the receive waited out its own timeout after the session was closed")
	}
}

// TestLocalBidirectionalChannel_CloseReleasesPeerSend verifies that closing one end
// releases a sender parked on a full buffer at the other end.
func TestLocalBidirectionalChannel_CloseReleasesPeerSend(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	// Fill the buffer from left to right; nothing drains it.
	for i := range 10 {
		require.NoError(t, leftSession.Send(ctx, []byte{byte(i)}))
	}

	// The next send parks because the buffer is full.
	sendErrChan := make(chan error, 1)
	go func() {
		sendErrChan <- leftSession.Send(ctx, []byte{11})
	}()

	// Closing the peer must release the parked sender on the other end.
	rightSession.Close()

	select {
	case err := <-sendErrChan:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "session is closed")
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for the peer's close to release a parked send")
	}
}

// TestLocalBidirectionalChannel_SendFailsWhenPeerClosed verifies that Send fails immediately
// when the peer session is closed, even when the write buffer has available capacity.
func TestLocalBidirectionalChannel_SendFailsWhenPeerClosed(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	// Close the peer session with an empty buffer.
	rightSession.Close()

	// All sends should fail immediately even though the buffer has room.
	for i := range 10 {
		err := leftSession.Send(ctx, []byte{byte(i)})
		require.Error(t, err, "send %d should fail when peer is closed", i)
		assert.Contains(t, err.Error(), "session is closed")
	}
}

// TestLocalBidirectionalChannel_CancelledContextBufferedSend verifies that a send which fits
// in the buffer succeeds deterministically even when the context is already cancelled. This
// pins down the non-blocking first attempt in send: without it the two cases would race.
func TestLocalBidirectionalChannel_CancelledContextBufferedSend(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // pre-cancel the context

	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()

	for i := range 5 {
		assert.NoError(t, leftSession.Send(ctx, []byte{byte(i)}))
	}
}

// TestLocalBidirectionalChannel_NilContext verifies Send handles a nil context safely.
func TestLocalBidirectionalChannel_NilContext(t *testing.T) {
	channel, err := ttx.NewLocalBidirectionalChannel(t.Context(), "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	//nolint:staticcheck // SA1012: explicitly testing that Send handles a nil context safely without panic
	err = leftSession.Send(nil, []byte("test"))
	require.NoError(t, err)
}

// TestLocalBidirectionalChannel_ConcurrentCloseAndOperations tests concurrent usage of session methods.
func TestLocalBidirectionalChannel_ConcurrentCloseAndOperations(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	var wg sync.WaitGroup

	// Continually calling Info() on left.
	wg.Go(func() {
		for range 100 {
			_ = leftSession.Info()
		}
	})

	// Continually calling Receive() on left.
	wg.Go(func() {
		for range 100 {
			_ = leftSession.Receive()
		}
	})

	// Sending messages on left.
	wg.Go(func() {
		for i := range 100 {
			_ = leftSession.Send(ctx, []byte{byte(i)})
		}
	})

	// Continually calling Receive() and reading on right.
	wg.Go(func() {
		for range 100 {
			ch := rightSession.Receive()
			if ch != nil {
				select {
				case <-ch:
				default:
				}
			}
		}
	})

	// Close both sides concurrently with all of the above.
	wg.Go(func() {
		time.Sleep(1 * time.Millisecond)
		leftSession.Close()
	})
	wg.Go(func() {
		time.Sleep(2 * time.Millisecond)
		rightSession.Close()
	})

	wg.Wait()
}

// TestLocalBidirectionalChannel_BothSidesClosed verifies closing both left and right sessions
// does not panic with close of closed channel or cause any errors.
func TestLocalBidirectionalChannel_BothSidesClosed(t *testing.T) {
	ctx := t.Context()
	channel, err := ttx.NewLocalBidirectionalChannel(ctx, "caller", "ctx-id", "endpoint", []byte("pkid"))
	require.NoError(t, err)

	leftSession := channel.LeftSession()
	rightSession := channel.RightSession()

	// Close both sessions multiple times.
	leftSession.Close()
	leftSession.Close()
	rightSession.Close()
	rightSession.Close()

	assert.True(t, leftSession.Info().Closed)
	assert.True(t, rightSession.Info().Closed)

	msgLeft, okLeft := <-leftSession.Receive()
	assert.False(t, okLeft)
	assert.Nil(t, msgLeft)

	msgRight, okRight := <-rightSession.Receive()
	assert.False(t, okRight)
	assert.Nil(t, msgRight)

	require.Error(t, leftSession.Send(ctx, []byte("data")))
	require.Error(t, rightSession.Send(ctx, []byte("data")))
}
