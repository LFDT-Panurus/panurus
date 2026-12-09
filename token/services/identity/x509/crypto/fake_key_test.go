/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import "github.com/hyperledger/fabric-lib-go/bccsp"

type FakeKey struct{}

func (t *FakeKey) Bytes() ([]byte, error) {
	panic("implement me")
}

func (t *FakeKey) SKI() []byte {
	panic("implement me")
}

func (t *FakeKey) Symmetric() bool {
	panic("implement me")
}

func (t *FakeKey) Private() bool {
	panic("implement me")
}

func (t *FakeKey) PublicKey() (bccsp.Key, error) {
	panic("implement me")
}
