/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package guard

// Stop forwards to the wrapped token store when it runs background work, such as the notifier
// listener of the Postgres store. The wrapped store is behind an interface that has no Stop, so the
// method would otherwise not be promoted.
func (g *guardedTokenStore) Stop() error { return stopStore(g.TokenStore) }

// Stop forwards to the wrapped identity store when it runs background work. See guardedTokenStore.Stop.
func (g *guardedIdentityStore) Stop() error { return stopStore(g.IdentityStore) }

// Stop forwards to the wrapped transaction store when it runs background work. See guardedTokenStore.Stop.
func (g *guardedOwnerTx) Stop() error { return stopStore(g.TokenTransactionStore) }

func stopStore(s any) error {
	if st, ok := s.(interface{ Stop() error }); ok {
		return st.Stop()
	}

	return nil
}
