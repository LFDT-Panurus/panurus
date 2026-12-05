/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

// Driver models the network driver factory
type Driver interface {
	// New returns a new network instance for the passed network and channel (if applicable)
	New(network, channel string) (Network, error)
}

// Stopper is implemented by a Network or a Driver that runs background work, such as recovery
// sweeps, finality pollers or watchers. The network provider calls Stop from SDK.Stop, after the
// node drains and before the underlying SDK stops.
//
// Stop must be idempotent and must return once the background work has ended or a bounded wait
// has elapsed.
type Stopper interface {
	// Stop ends the background work.
	Stop() error
}
