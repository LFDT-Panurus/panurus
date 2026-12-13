/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package interactive

import "time"

// Default operational parameters for the CertificationClient.
const (
	// defaultMaxAttempts is the default number of times a certification request
	// is retried before giving up and pushing the tokens back to the queue.
	defaultMaxAttempts = 3
	// defaultWaitTime is the default backoff duration between retry attempts.
	defaultWaitTime = 10 * time.Second
	// defaultBatchSize is the default maximum number of tokens per certification batch.
	defaultBatchSize = 10
	// defaultBufferSize is the default capacity of the incoming token channel.
	defaultBufferSize = 1000
	// defaultFlushInterval is the default period after which a partial batch is
	// flushed to the worker pool even if it has not reached BatchSize.
	defaultFlushInterval = 5 * time.Second
	// defaultWorkers is the default number of worker goroutines processing certification batches.
	defaultWorkers = 1
	// defaultResponseTimeout is the maximum time the client waits for the certifier
	// to respond before treating the request as failed.
	defaultResponseTimeout = 60 * time.Second

	// maxTokensPerRequest is the maximum number of token IDs accepted in a single
	// certification request. Requests exceeding this limit are rejected to prevent
	// resource exhaustion on the certifier node.
	maxTokensPerRequest = 500

	// maxRequestBytes is the maximum byte-length of the cryptographic request payload
	// in a CertificationRequest. Requests exceeding this limit are rejected to prevent
	// memory exhaustion on the certifier node.
	maxRequestBytes = 1 << 20 // 1 MiB
)
