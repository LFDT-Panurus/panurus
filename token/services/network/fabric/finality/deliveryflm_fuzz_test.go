/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package finality_test

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/finality"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/protobuf/proto"
)

func FuzzEndorserTxInfoMapperMapTxDataNoPanic(f *testing.F) {
	mapper := &finality.EndorserTxInfoMapper{
		Network:       "net",
		KeyTranslator: &keys.Translator{},
	}

	chdr, _ := proto.Marshal(&common.ChannelHeader{
		Type: int32(common.HeaderType_ENDORSER_TRANSACTION),
		TxId: "tx1",
	})
	txBytes, _ := proto.Marshal(&peer.Transaction{})
	payl, _ := proto.Marshal(&common.Payload{
		Header: &common.Header{ChannelHeader: chdr},
		Data:   txBytes,
	})
	env, _ := proto.Marshal(&common.Envelope{Payload: payl})

	f.Add(env, []byte{byte(peer.TxValidationCode_VALID)}, uint64(0))
	f.Add(env, []byte{byte(peer.TxValidationCode_MVCC_READ_CONFLICT)}, uint64(0))
	f.Add(env, []byte{}, uint64(0))
	f.Add([]byte{}, []byte{}, uint64(0))
	f.Add([]byte{0xff, 0x00, 0x01}, []byte{0x00}, uint64(5))

	f.Fuzz(func(_ *testing.T, tx []byte, txFilter []byte, txNum uint64) {
		meta := &common.BlockMetadata{
			Metadata: [][]byte{{}, {}, txFilter},
		}
		_, _ = mapper.MapTxData(context.Background(), tx, meta, 1, txNum)
		_, _ = mapper.MapTxData(context.Background(), tx, nil, 1, txNum)
	})
}
