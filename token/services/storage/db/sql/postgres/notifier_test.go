/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	fscPostgres "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/postgres"
	"github.com/jackc/pgxlisten"
	"github.com/stretchr/testify/require"
)

// mockListener implements the databaseListener interface for testing
type mockListener struct {
	ListenFN func(context.Context) error
	HandleFN func(string, pgxlisten.Handler)
}

// Listen calls the wrapped function
func (m *mockListener) Listen(ctx context.Context) error {
	if m.ListenFN != nil {
		return m.ListenFN(ctx)
	}

	return errors.New("mock listen not implemented")
}

// Handle calls the wrapped function
func (m *mockListener) Handle(table string, handler pgxlisten.Handler) {
	if m.HandleFN != nil {
		m.HandleFN(table, handler)
	}
}

// TestNotifierSubscribeError tests that Subscribe returns an error when listener fails to start
func TestNotifierSubscribeError(t *testing.T) {
	// Create a notifier with a listener that will fail during Listen
	listenerErrChan := make(chan error, 1)
	mockListener := &mockListener{
		ListenFN: func(ctx context.Context) error {
			return errors.New("listener failed to start")
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table:       "test_table",
		writeDB:     nil, // Not used in this test
		listener:    mockListener,
		listenerErr: listenerErrChan,
		closed:      false,
		ctx:         ctx,
		cancel:      cancel,
	}

	// Subscribe should return the listener error
	err := db.Subscribe(func(operation driver.Operation, m map[driver.ColumnKey]string) {})
	require.Error(t, err)
	require.Contains(t, err.Error(), "listener failed to start")
}

// TestNotifierSubscribeInstallsSchemaOnce tests that the notification schema
// (trigger) is installed lazily on the first subscription only.
func TestNotifierSubscribeInstallsSchemaOnce(t *testing.T) {
	var schemaCalls int
	listenStarted := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table: "test_table",
		listener: &mockListener{
			ListenFN: func(ctx context.Context) error {
				listenStarted <- struct{}{}
				<-ctx.Done()

				return ctx.Err()
			},
		},
		listenerErr: make(chan error, 1),
		ctx:         ctx,
		cancel:      cancel,
	}
	db.ensureSchema = func() error {
		require.Empty(t, listenStarted, "schema must be installed before the listener starts")
		schemaCalls++

		return nil
	}

	for range 3 {
		require.NoError(t, db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {}))
	}
	require.Equal(t, 1, schemaCalls, "schema must be installed exactly once, on first subscription")
}

// TestNotifierSubscribeSchemaError tests that Subscribe surfaces a schema
// installation failure and does not start the listener.
func TestNotifierSubscribeSchemaError(t *testing.T) {
	var listenCalled bool
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table: "test_table",
		listener: &mockListener{
			ListenFN: func(ctx context.Context) error {
				listenCalled = true

				return nil
			},
		},
		listenerErr: make(chan error, 1),
		ctx:         ctx,
		cancel:      cancel,
	}
	db.ensureSchema = func() error { return errors.New("no DDL permissions") }

	err := db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {})
	require.Error(t, err)
	require.Contains(t, err.Error(), "no DDL permissions")
	require.False(t, listenCalled, "listener must not start when schema installation fails")
}

// TestNotifierSubscribeSchemaFailureIsFinal tests that a schema installation
// failure is final: it is not retried and every Subscribe returns it.
func TestNotifierSubscribeSchemaFailureIsFinal(t *testing.T) {
	var schemaCalls int
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table:       "test_table",
		listener:    &mockListener{},
		listenerErr: make(chan error, 1),
		ctx:         ctx,
		cancel:      cancel,
	}
	db.ensureSchema = func() error {
		schemaCalls++

		return errors.New("no DDL permissions")
	}

	for range 3 {
		err := db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {})
		require.ErrorContains(t, err, "no DDL permissions")
	}
	require.Equal(t, 1, schemaCalls, "a failed installation must not be retried")
}

// TestNotifierSubscribeSchemaErrorAllSubscribers tests that concurrent
// subscribers all observe a schema installation failure.
func TestNotifierSubscribeSchemaErrorAllSubscribers(t *testing.T) {
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table:       "test_table",
		listener:    &mockListener{},
		listenerErr: make(chan error, 1),
		ctx:         ctx,
		cancel:      cancel,
	}
	db.ensureSchema = func() error {
		<-release

		return errors.New("no DDL permissions")
	}

	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			errs[i] = db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {})
		})
	}
	close(release)
	wg.Wait()
	for _, err := range errs {
		require.ErrorContains(t, err, "no DDL permissions")
	}
}

// TestNotifierCloseDuringSchemaInstall tests that closing the notifier while
// the schema is being installed neither panics nor starts the listener.
func TestNotifierCloseDuringSchemaInstall(t *testing.T) {
	installing := make(chan struct{})
	release := make(chan struct{})
	var listenCalled bool
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table: "test_table",
		listener: &mockListener{
			ListenFN: func(ctx context.Context) error {
				listenCalled = true

				return nil
			},
		},
		listenerErr: make(chan error, 1),
		ctx:         ctx,
		cancel:      cancel,
	}
	db.ensureSchema = func() error {
		close(installing)
		<-release

		return nil
	}

	subscribed := make(chan error, 1)
	go func() {
		subscribed <- db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {})
	}()
	<-installing
	require.NoError(t, db.Close())
	close(release)

	err := <-subscribed
	require.Error(t, err, "subscribing to a notifier closed mid-install must fail")
	require.False(t, listenCalled, "listener must not start after Close")
}

// TestNotifierSkipSchemaManagement tests that a notifier with schema
// management disabled runs no DDL and still starts the listener.
func TestNotifierSkipSchemaManagement(t *testing.T) {
	listenStarted := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table: "test_table",
		listener: &mockListener{
			ListenFN: func(ctx context.Context) error {
				listenStarted <- struct{}{}
				<-ctx.Done()

				return ctx.Err()
			},
		},
		listenerErr: make(chan error, 1),
		ctx:         ctx,
		cancel:      cancel,
	}
	db.ensureSchema = func() error {
		t.Error("no DDL must run when schema management is disabled")

		return nil
	}
	db.skipSchemaManagement()

	require.NoError(t, db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {}))
	select {
	case <-listenStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("listener did not start")
	}
}

// TestNotifierLazyTriggerInstall verifies against a real Postgres that no
// trigger exists before the first subscription, that subscribing installs it,
// and that notifications are delivered afterwards.
func TestNotifierLazyTriggerInstall(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	dbs, err := fscPostgres.NewDbProvider().Get(fscPostgres.Opts{
		DataSource:   pgConnStr,
		MaxOpenConns: 5,
		MaxIdleConns: 2,
		MaxIdleTime:  time.Minute,
	})
	require.NoError(t, err)

	const table = "lazy_trigger_test"
	_, err = dbs.WriteDB.Exec("CREATE TABLE " + table + " (id TEXT PRIMARY KEY)")
	require.NoError(t, err)

	n := NewNotifier(dbs.WriteDB, table, pgConnStr, AllOperations, *NewSimplePrimaryKey("id"))
	defer func() { require.NoError(t, n.Close()) }()

	triggerCount := func() int {
		var count int
		require.NoError(t, dbs.WriteDB.QueryRow(
			`SELECT count(*) FROM pg_trigger WHERE tgname = $1`, "trigger_"+table).Scan(&count))

		return count
	}
	require.Zero(t, triggerCount(), "no trigger must exist before the first subscription")

	notified := make(chan struct{}, 1)
	require.NoError(t, n.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {
		select {
		case notified <- struct{}{}:
		default:
		}
	}))
	require.Equal(t, 1, triggerCount(), "the first subscription must install the trigger")

	// A single insert suffices: Subscribe returns only once the listener has
	// registered LISTEN, so this row cannot be emitted into a channel nobody is
	// listening on. This used to need a retry-insert loop, which is what put the
	// startup race on the record in #2043.
	_, err = dbs.WriteDB.Exec("INSERT INTO "+table+" (id) VALUES ($1)", "id1")
	require.NoError(t, err)

	select {
	case <-notified:
	case <-time.After(15 * time.Second):
		t.Fatal("no notification received for a row written after Subscribe returned")
	}
}

// TestNotifierSubscribeClosed tests that Subscribe returns an error when notifier is closed
func TestNotifierSubscribeClosed(t *testing.T) {
	db := &Notifier{
		table:    "test_table",
		writeDB:  nil,
		listener: &mockListener{},
		closed:   true, // Mark as closed
	}

	// Subscribe should return "notifier is closed" error
	err := db.Subscribe(func(operation driver.Operation, m map[driver.ColumnKey]string) {})
	require.ErrorIs(t, err, ErrNotifierClosed)
}

// TestNotifierClose tests that Close properly cleans up resources
func TestNotifierClose(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	db := &Notifier{
		table:            "test_table",
		writeDB:          nil,
		notifyOperations: []driver.Operation{driver.Insert},
		primaryKeys:      []PrimaryKey{},
		listener:         &mockListener{},
		listenerErr:      make(chan error, 1),
		subscribers:      []driver.TriggerCallback{},
		closed:           false,
		ctx:              ctx,
		cancel:           cancel,
	}

	// Add a dummy subscriber to test cleanup
	db.subscribers = append(db.subscribers, func(operation driver.Operation, m map[driver.ColumnKey]string) {})

	// Close should not panic and should set closed flag
	err := db.Close()
	require.NoError(t, err)
	require.True(t, db.closed)
	require.Nil(t, db.subscribers) // Should be nil after Close
}

// TestNotifierListenerErrorChannel tests that ListenerError returns a channel that receives errors
func TestNotifierListenerErrorChannel(t *testing.T) {
	errChan := make(chan error, 1)
	db := &Notifier{
		table:       "test_table",
		writeDB:     nil,
		listener:    &mockListener{},
		listenerErr: errChan,
		closed:      false,
	}

	// Send an error to the channel
	testErr := errors.New("test listener error")
	errChan <- testErr

	// ListenerError should return a channel that receives the error
	listenerErrChan := db.ListenerError()
	select {
	case receivedErr := <-listenerErrChan:
		require.Equal(t, testErr, receivedErr)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("timed out waiting for error from ListenerError channel")
	}
}

// TestNotifierSubscribeAfterClose tests that Subscribe returns error when called after Close
func TestNotifierSubscribeAfterClose(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	db := &Notifier{
		table:            "test_table",
		writeDB:          nil,
		notifyOperations: []driver.Operation{driver.Insert},
		primaryKeys:      []PrimaryKey{},
		listener:         &mockListener{},
		listenerErr:      make(chan error, 1),
		subscribers:      []driver.TriggerCallback{},
		closed:           false,
		ctx:              ctx,
		cancel:           cancel,
	}

	// Close the notifier
	err := db.Close()
	require.NoError(t, err)
	require.True(t, db.closed)

	// Subscribe after close should return error
	err = db.Subscribe(func(operation driver.Operation, m map[driver.ColumnKey]string) {})
	require.ErrorIs(t, err, ErrNotifierClosed)
}

// TestNotifierSubscriberAccessSafety tests that subscriber access is thread-safe
func TestNotifierSubscriberAccessSafety(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table:       "test_table",
		writeDB:     nil,
		listener:    &mockListener{},
		listenerErr: make(chan error, 1),
		closed:      false,
		subscribers: []driver.TriggerCallback{},
		mu:          sync.RWMutex{},
		ctx:         ctx,
		cancel:      cancel,
	}

	// Track callbacks received
	var callbackCount int
	var mutex sync.Mutex

	// Subscribe multiple goroutines
	var wg sync.WaitGroup
	numGoroutines := 10
	subscriptionsPerGoroutine := 100

	for range numGoroutines {
		wg.Go(func() {
			for range subscriptionsPerGoroutine {
				_ = db.Subscribe(func(operation driver.Operation, m map[driver.ColumnKey]string) {
					mutex.Lock()
					callbackCount++
					mutex.Unlock()
				})
			}
		})
	}

	// Wait for all subscriptions to complete
	wg.Wait()

	// Trigger a notification to test thread-safe access
	db.dispatch(driver.Insert, map[driver.ColumnKey]string{"test": "value"})

	// Give time for callbacks to execute
	time.Sleep(50 * time.Millisecond)

	// Verify all subscribers were called
	mutex.Lock()
	expectedCount := numGoroutines * subscriptionsPerGoroutine
	require.Equal(t, expectedCount, callbackCount, "Expected %d callbacks, got %d", expectedCount, callbackCount)
	mutex.Unlock()
}

// TestNotifierConcurrentSubscribeAndClose tests concurrent Subscribe and Close operations
func TestNotifierConcurrentSubscribeAndClose(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	db := &Notifier{
		table:   "test_table",
		writeDB: nil,
		listener: &mockListener{
			ListenFN: func(ctx context.Context) error {
				// Simulate a listener that runs for a short time then returns nil
				ticker := time.NewTicker(20 * time.Millisecond)
				defer ticker.Stop()
				select {
				case <-ctx.Done():

					return ctx.Err()
				case <-ticker.C:

					return nil
				}
			},
		},
		listenerErr: make(chan error, 1),
		closed:      false,
		subscribers: []driver.TriggerCallback{},
		mu:          sync.RWMutex{},
		startOnce:   sync.Once{},
		closeOnce:   sync.Once{},
		ctx:         ctx,
		cancel:      cancel,
	}

	var wg sync.WaitGroup
	numSubscribeGoroutines := 5

	// Start goroutines that repeatedly subscribe
	for range numSubscribeGoroutines {
		wg.Go(func() {
			for range 10 {
				_ = db.Subscribe(func(operation driver.Operation, m map[driver.ColumnKey]string) {})
				time.Sleep(1 * time.Millisecond)
			}
		})
	}

	// Start a goroutine that closes the notifier after a short delay
	wg.Go(func() {
		time.Sleep(30 * time.Millisecond) // Wait for some subscriptions to happen
		_ = db.Close()
	})

	// Wait for all goroutines to complete
	wg.Wait()

	// After close, subscribers should be nil
	require.Nil(t, db.subscribers)
	require.True(t, db.closed)
}

func TestNotifierPayloadParsing(t *testing.T) {
	h := &notificationHandler{
		table: "test_table",
		primaryKeys: []PrimaryKey{
			{name: "id1", valueDecoder: identity},
			{name: "id2", valueDecoder: identity},
		},
	}

	// Test valid INSERT
	payload := `["INSERT", "val1", "val2"]`
	op, m, err := h.parsePayload(payload)
	require.NoError(t, err)
	require.Equal(t, driver.Insert, op)
	require.Equal(t, map[driver.ColumnKey]string{"id1": "val1", "id2": "val2"}, m)

	// Test valid UPDATE
	payload = `["UPDATE", "val1", "val2"]`
	op, m, err = h.parsePayload(payload)
	require.NoError(t, err)
	require.Equal(t, driver.Update, op)
	require.Equal(t, map[driver.ColumnKey]string{"id1": "val1", "id2": "val2"}, m)

	// Test valid DELETE
	payload = `["DELETE", "val1", "val2"]`
	op, m, err = h.parsePayload(payload)
	require.NoError(t, err)
	require.Equal(t, driver.Delete, op)
	require.Equal(t, map[driver.ColumnKey]string{"id1": "val1", "id2": "val2"}, m)

	// Test malformed JSON
	payload = `["INSERT", "val1"`
	_, _, err = h.parsePayload(payload)
	require.Error(t, err)

	// Test wrong number of items
	payload = `["INSERT", "val1"]`
	_, _, err = h.parsePayload(payload)
	require.Error(t, err)

	// Test unknown operation
	payload = `["UNKNOWN", "val1", "val2"]`
	_, _, err = h.parsePayload(payload)
	require.Error(t, err)
}

func TestNotifierGetSchema(t *testing.T) {
	db := &Notifier{
		table:            "test_table",
		notifyOperations: []driver.Operation{driver.Insert},
		primaryKeys: []PrimaryKey{
			{name: "id1", valueDecoder: identity},
		},
	}

	schema := db.GetSchema()
	require.Contains(t, schema, `output = json_build_array(TG_OP, row."id1"::text)::text;`)
	require.Contains(t, schema, `PERFORM pg_notify(TG_ARGV[0], output);`)
	require.Contains(t, schema, `CREATE OR REPLACE TRIGGER "trigger_test_table"`)
	require.Contains(t, schema, `AFTER INSERT ON test_table`)
	require.Contains(t, schema, fmt.Sprintf(`FOR EACH ROW EXECUTE PROCEDURE notify_channel_by_id1('%s')`, pgChannelName("test_table")))

	// Test with schema-qualified table name
	db.table = "public.test_table"
	schema = db.GetSchema()
	require.Contains(t, schema, `CREATE OR REPLACE TRIGGER "trigger_public.test_table"`)
	require.Contains(t, schema, `AFTER INSERT ON public.test_table`)
	require.Contains(t, schema, fmt.Sprintf(`FOR EACH ROW EXECUTE PROCEDURE notify_channel_by_id1('%s')`, pgChannelName("public.test_table")))
}

func TestNotifierMultiTMSSharedPKNoClobber(t *testing.T) {
	pks := []PrimaryKey{
		{name: "tx_id", valueDecoder: identity},
		{name: "idx", valueDecoder: identity},
	}
	n1 := &Notifier{
		table:            "tms1_tokens",
		channelName:      pgChannelName("tms1_tokens"),
		notifyOperations: []driver.Operation{driver.Insert, driver.Update},
		primaryKeys:      pks,
	}
	n2 := &Notifier{
		table:            "tms2_tokens",
		channelName:      pgChannelName("tms2_tokens"),
		notifyOperations: []driver.Operation{driver.Insert, driver.Update},
		primaryKeys:      pks,
	}
	require.NotEqual(t, n1.channelName, n2.channelName)

	stmts1 := n1.schemaStatements()
	stmts2 := n2.schemaStatements()
	require.Len(t, stmts1, 2)
	require.Len(t, stmts2, 2)

	// Both tables share the exact same trigger function definition (using TG_ARGV[0]),
	// so installing n2's schema does not clobber n1's notification channel.
	require.Equal(t, stmts1[0], stmts2[0])
	require.Contains(t, stmts1[0], `PERFORM pg_notify(TG_ARGV[0], output);`)
	require.NotContains(t, stmts1[0], n1.channelName)
	require.NotContains(t, stmts1[0], n2.channelName)

	// Each trigger passes its own channel name as the trigger argument.
	require.Contains(t, stmts1[1], fmt.Sprintf(`EXECUTE PROCEDURE notify_channel_by_tx_id_idx('%s')`, n1.channelName))
	require.Contains(t, stmts2[1], fmt.Sprintf(`EXECUTE PROCEDURE notify_channel_by_tx_id_idx('%s')`, n2.channelName))
}

func TestNotifierUnsubscribeAllNoPanic(t *testing.T) {
	called := 0
	n := &Notifier{
		subscribers: []driver.TriggerCallback{
			func(driver.Operation, map[driver.ColumnKey]string) { called++ },
		},
	}
	require.NoError(t, n.UnsubscribeAll())
	require.Empty(t, n.subscribers)

	// Dispatching after UnsubscribeAll must not panic on nil callbacks.
	require.NotPanics(t, func() {
		n.dispatch(driver.Insert, map[driver.ColumnKey]string{"id": "1"})
	})
	require.Equal(t, 0, called)
}

func TestRedactDataSource(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		// #nosec
		{
			name:     "classic URL",
			input:    "postgres://alice:s3cr3t@localhost:5432/mydb",
			expected: "postgres://alice:xxxxx@localhost:5432/mydb",
		},
		// #nosec
		{
			name:     "postgresql scheme with password",
			input:    "postgresql://bob:hunter2@db.example.com/prod",
			expected: "postgresql://bob:xxxxx@db.example.com/prod",
		},
		{
			name:     "URL without password",
			input:    "postgres://alice@localhost:5432/mydb",
			expected: "postgres://alice@localhost:5432/mydb",
		},
		{
			name:     "URL without user info",
			input:    "postgres://localhost:5432/mydb",
			expected: "postgres://localhost:5432/mydb",
		},
		{
			name:     "DSN key=value with quoted password",
			input:    "host=localhost user=alice password='s3cr3t' dbname=mydb",
			expected: "host=localhost user=alice password=xxxxx dbname=mydb",
		},
		{
			name:     "DSN key=value with unquoted password",
			input:    "host=localhost user=alice password=s3cr3t dbname=mydb",
			expected: "host=localhost user=alice password=xxxxx dbname=mydb",
		},
		{
			name:     "DSN key=value without password",
			input:    "host=localhost user=alice dbname=mydb",
			expected: "host=localhost user=alice dbname=mydb",
		},
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
		{
			name:     "DSN with quoted password containing spaces",
			input:    "host=localhost password='my secret pass' dbname=mydb",
			expected: "host=localhost password=xxxxx dbname=mydb",
		},
		// #nosec
		{
			name:     "DSN with quoted password containing escaped single quote",
			input:    `host=localhost password='my\'secret' dbname=mydb`,
			expected: "host=localhost password=xxxxx dbname=mydb",
		},
		// #nosec
		{
			name:     "DSN with quoted password ending in escaped backslash",
			input:    `host=localhost password='secret\\' dbname=mydb`,
			expected: "host=localhost password=xxxxx dbname=mydb",
		},
		// #nosec
		{
			name:     "DSN with spaces around equals sign",
			input:    `host=localhost password = 'secret' dbname=mydb`,
			expected: "host=localhost password=xxxxx dbname=mydb",
		},
		// #nosec
		{
			name:     "malformed postgres URL does not leak password",
			input:    "postgres://user:super%secret@localhost:5432/mydb",
			expected: "postgres://<redacted-invalid-url>",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, redactDataSource(tc.input))
		})
	}
}

// TestHandleBacklogSignalsListening covers the hook the readiness guarantee rests
// on: pgxlisten calls HandleBacklog once it has issued LISTEN, and that is what
// tells Subscribe the channel is live. See #2043.
func TestHandleBacklogSignalsListening(t *testing.T) {
	var calls int
	h := &notificationHandler{table: "test_table", onListening: func() { calls++ }}

	require.NoError(t, h.HandleBacklog(t.Context(), "notify_test", nil))
	require.Equal(t, 1, calls)

	// Called again on every reconnect, and a nil hook must be tolerated.
	require.NoError(t, h.HandleBacklog(t.Context(), "notify_test", nil))
	require.Equal(t, 2, calls)
	require.NoError(t, (&notificationHandler{table: "test_table"}).HandleBacklog(t.Context(), "notify_test", nil))
}

// TestNotifierSubscribeWaitsForListening verifies that the first Subscribe does
// not return until the listener has registered LISTEN. Before #2043 it returned
// after a blind 100ms, so a row written straight afterwards could be emitted
// before the channel existed and was then dropped by Postgres for good.
func TestNotifierSubscribeWaitsForListening(t *testing.T) {
	const listenDelay = 300 * time.Millisecond

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table:              "test_table",
		listenerErr:        make(chan error, 1),
		ready:              make(chan struct{}),
		listenReadyTimeout: 5 * time.Second,
		ctx:                ctx,
		cancel:             cancel,
	}
	db.listener = &mockListener{
		ListenFN: func(ctx context.Context) error {
			time.Sleep(listenDelay)
			db.markListening()
			<-ctx.Done()

			return ctx.Err()
		},
	}

	start := time.Now()
	require.NoError(t, db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {}))
	require.GreaterOrEqual(t, time.Since(start), listenDelay,
		"Subscribe must not return before the listener is listening")

	// Later subscriptions do not wait again: the channel is already live.
	start = time.Now()
	require.NoError(t, db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {}))
	require.Less(t, time.Since(start), listenDelay)
}

// TestNotifierSubscribeSucceedsWhenListenIsSlow verifies that a listener which
// has not registered LISTEN within the timeout does not fail the subscription:
// it keeps retrying, and refusing to subscribe would be worse than subscribing
// late.
func TestNotifierSubscribeSucceedsWhenListenIsSlow(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table: "test_table",
		listener: &mockListener{
			ListenFN: func(ctx context.Context) error {
				<-ctx.Done() // never signals readiness

				return ctx.Err()
			},
		},
		listenerErr:        make(chan error, 1),
		ready:              make(chan struct{}),
		listenReadyTimeout: 50 * time.Millisecond,
		ctx:                ctx,
		cancel:             cancel,
	}

	require.NoError(t, db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {}))
}

// TestNotifierSubscribeReturnsListenerErrorWhileWaiting verifies that a listener
// failing while Subscribe waits for readiness is reported rather than waited out,
// and that the error stays observable for later subscribers and ListenerError.
func TestNotifierSubscribeReturnsListenerErrorWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{
		table: "test_table",
		listener: &mockListener{
			ListenFN: func(context.Context) error {
				return errors.New("listen failed late")
			},
		},
		listenerErr:        make(chan error, 1),
		ready:              make(chan struct{}),
		listenReadyTimeout: 5 * time.Second,
		ctx:                ctx,
		cancel:             cancel,
	}

	start := time.Now()
	err := db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {})
	require.ErrorContains(t, err, "listen failed late")
	require.Less(t, time.Since(start), db.listenReadyTimeout, "the error must not be waited out")

	select {
	case reposted := <-db.ListenerError():
		require.ErrorContains(t, reposted, "listen failed late")
	default:
		t.Fatal("the consumed listener error was not put back on the channel")
	}
}

// TestNotifierSubscribeDuringCloseDoesNotPanic covers a latent panic in the
// Subscribe error path: Close closes listenerErr, and Subscribe used to put a
// consumed error straight back on it, so a Subscribe racing a Close could send on
// a closed channel. Waiting for LISTEN widened that window from 100ms to seconds,
// which is how it came up in #2043.
func TestNotifierSubscribeDuringCloseDoesNotPanic(t *testing.T) {
	for range 200 {
		ctx, cancel := context.WithCancel(t.Context())
		db := &Notifier{
			table: "test_table",
			listener: &mockListener{
				ListenFN: func(ctx context.Context) error {
					<-ctx.Done()

					return ctx.Err()
				},
			},
			listenerErr:        make(chan error, 1),
			ready:              make(chan struct{}),
			listenReadyTimeout: time.Minute, // never reached: Close ends the wait
			ctx:                ctx,
			cancel:             cancel,
		}

		var wg sync.WaitGroup
		wg.Go(func() { _ = db.Subscribe(func(driver.Operation, map[driver.ColumnKey]string) {}) })
		wg.Go(func() { require.NoError(t, db.Close()) })
		wg.Wait()
		cancel()
	}
}

// TestNotifierSubscribeAfterCloseReportsShutdown verifies that a Subscribe which
// reads from the closed error channel reports the shutdown rather than reporting
// success: nothing ever sends nil on that channel, so a nil means it was closed.
func TestNotifierSubscribeAfterCloseReportsShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	db := &Notifier{table: "test_table", listenerErr: make(chan error, 1), ctx: ctx, cancel: cancel}
	close(db.listenerErr)

	require.ErrorIs(t, db.takeListenerErr(nil), context.Canceled)
}

// TestNotifierTakeListenerErrNilWithLiveContext pins the fallback: a closed error
// channel must never be reported as success even if the context has not been
// cancelled, so that the shutdown signal does not depend on Close cancelling
// before it closes the channel.
func TestNotifierTakeListenerErrNilWithLiveContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db := &Notifier{table: "test_table", listenerErr: make(chan error, 1), ctx: ctx, cancel: cancel}
	close(db.listenerErr)

	require.ErrorIs(t, db.takeListenerErr(nil), ErrNotifierClosed)
}

func TestRedactDataSourceQueryParamAndUppercaseScheme(t *testing.T) {
	redactedQuery := redactDataSource("postgres://user@localhost:5432/mydb?password=supersecret&sslpassword=keypass&sslmode=disable")
	require.NotContains(t, redactedQuery, "supersecret")
	require.NotContains(t, redactedQuery, "keypass")
	require.Contains(t, redactedQuery, "sslmode=disable")

	redactedUpper := redactDataSource("POSTGRES://user:supersecret@localhost:5432/mydb")
	require.NotContains(t, redactedUpper, "supersecret")
	require.Contains(t, redactedUpper, "xxxxx")

	redactedMalformedQuery := redactDataSource("postgres://user@localhost:5432/mydb?password=super%secret")
	require.NotContains(t, redactedMalformedQuery, "super%secret")
	require.NotContains(t, redactedMalformedQuery, "secret")

	redactedLeadingSpace := redactDataSource("  postgres://user:supersecret@localhost:5432/mydb")
	require.NotContains(t, redactedLeadingSpace, "supersecret")

	redactedUpperKV := redactDataSource("host=localhost PASSWORD=supersecret dbname=mydb")
	require.NotContains(t, redactedUpperKV, "supersecret")

	redactedUnclosedQuote := redactDataSource("host=localhost password='my secret")
	require.NotContains(t, redactedUnclosedQuote, "secret")

	redactedMultilineUnclosed := redactDataSource("host=localhost password='line1\nsecret_line2")
	require.NotContains(t, redactedMultilineUnclosed, "line1")
	require.NotContains(t, redactedMultilineUnclosed, "secret_line2")
}

func TestNotifierStep5UsesDistinctFunctionName(t *testing.T) {
	n := &Notifier{
		table:       "tms1_tokens",
		channelName: "notify_abc",
		primaryKeys: []PrimaryKey{{name: "tx_id"}, {name: "idx"}},
		notifyOperations: []driver.Operation{
			driver.Insert,
		},
	}
	legacy := n.legacySchemaStatements()
	upgraded := n.schemaStatements()
	require.Contains(t, legacy[0], "FUNCTION notify_by_tx_id_idx()")
	require.Contains(t, upgraded[0], "FUNCTION notify_channel_by_tx_id_idx()")
	require.Contains(t, upgraded[1], "EXECUTE PROCEDURE notify_channel_by_tx_id_idx('notify_abc')")
}
