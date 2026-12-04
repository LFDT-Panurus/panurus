/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fscbench

import (
	"crypto/rand"
	"crypto/tls"
	"io"
	"os"
	"time"

	"go.yaml.in/yaml/v3"
	realgrpc "google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/view/client"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/view/grpc/server/protos"
)

// grpcBufferSize raises the grpc read and write buffers from the default 32k to 128k.
const grpcBufferSize = 128 * 1024

// ViewClient signs and sends view service commands.
type ViewClient struct {
	SignF       func(msg []byte) ([]byte, error)
	Creator     []byte
	TLSCertHash []byte
	Client      protos.ViewServiceClient
}

// CreateSignedCommand sets the header of command and signs it.
func (vc *ViewClient) CreateSignedCommand(command *protos.Command) (*protos.SignedCommand, error) {
	nonce := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}

	ts := timestamppb.New(time.Now())
	if err := ts.CheckValid(); err != nil {
		return nil, err
	}

	command.Header = &protos.Header{
		Timestamp:   ts,
		Nonce:       nonce,
		Creator:     vc.Creator,
		TlsCertHash: vc.TLSCertHash,
	}

	raw, err := proto.Marshal(command)
	if err != nil {
		return nil, err
	}

	signature, err := vc.SignF(raw)
	if err != nil {
		return nil, err
	}

	return &protos.SignedCommand{Command: raw, Signature: signature}, nil
}

// clientConfig is the content of client-config.yaml.
type clientConfig struct {
	Address      string
	SignerConfig struct {
		IdentityPath string
		KeyPath      string
	}
}

func readClientConfig(file string) (clientConfig, error) {
	var c clientConfig
	raw, err := os.ReadFile(file)
	if err != nil {
		return c, errors.Wrapf(err, "failed reading [%s]", file)
	}
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return c, errors.Wrapf(err, "failed unmarshalling [%s]", file)
	}
	if c.Address == "" || c.SignerConfig.IdentityPath == "" || c.SignerConfig.KeyPath == "" {
		return c, errors.Errorf("incomplete client config [%s]", file)
	}

	return c, nil
}

// SetupClient creates a ViewClient from the client config at confPath.
// The returned function closes its connection.
func SetupClient(confPath string) (*ViewClient, func(), error) {
	config, err := readClientConfig(confPath)
	if err != nil {
		return nil, nil, err
	}

	signer, err := client.NewX509SigningIdentity(config.SignerConfig.IdentityPath, config.SignerConfig.KeyPath)
	if err != nil {
		return nil, nil, err
	}
	signerIdentity, err := signer.Serialize()
	if err != nil {
		return nil, nil, err
	}

	// The server certificate is not verified: this is a benchmark client.
	conn, err := realgrpc.NewClient(config.Address,
		realgrpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{InsecureSkipVerify: true})), //nolint:gosec // benchmark only
		realgrpc.WithWriteBufferSize(grpcBufferSize),
		realgrpc.WithReadBufferSize(grpcBufferSize),
	)
	if err != nil {
		return nil, nil, err
	}

	vc := &ViewClient{
		SignF:   signer.Sign,
		Creator: signerIdentity,
		Client:  protos.NewViewServiceClient(conn),
	}

	return vc, func() { _ = conn.Close() }, nil
}
