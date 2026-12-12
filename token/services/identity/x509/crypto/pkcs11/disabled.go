//go:build !pkcs11

/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package pkcs11

import (
	"fmt"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-lib-go/bccsp"
)

type KeyIDMapping struct {
	SKI string `yaml:"SKI,omitempty"`
	ID  string `yaml:"ID,omitempty"`
}

type PKCS11Opts struct {
	// Default algorithms when not specified (Deprecated?)
	Security int    `yaml:"Security"`
	Hash     string `yaml:"Hash"`

	// PKCS11 options
	Library          string         `yaml:"Library"`
	Label            string         `yaml:"Label"`
	Pin              string         `yaml:"Pin"`
	SoftwareVerify   bool           `yaml:"SoftwareVerify,omitempty"`
	Immutable        bool           `yaml:"Immutable,omitempty"`
	AltID            string         `yaml:"AltId,omitempty"`
	KeyIDs           []KeyIDMapping `mapstructure:"KeyIds"             yaml:"KeyIds,omitempty"`
	SessionCacheSize uint           `yaml:"SessionCacheSize,omitempty"`
}

// String renders the PKCS11 With redacted Pin,
// So interpolated (with %v/%s/%+v) doesn't reach a log line.
func (o PKCS11Opts) String() string {
	return fmt.Sprintf(
		"{Security:%d Hash:%s Library:%s Label:%s Pin:[REDACTED] SoftwareVerify:%t Immutable:%t AltID:%s KeyIDs:%v SessionCacheSize:%d}",
		o.Security, o.Hash, o.Library, o.Label, o.SoftwareVerify, o.Immutable, o.AltID, o.KeyIDs, o.SessionCacheSize,
	)
}

// NewProvider returns an error when the binary was built without the pkcs11 build tag.
func NewProvider(opts any, ks bccsp.KeyStore, mapper func(ski []byte) []byte) (bccsp.BCCSP, error) {
	return nil, errors.New("pkcs11 not included in build. Use: go build -tags pkcs11")
}

// FindPKCS11Lib returns an error when the binary was built without the pkcs11 build tag.
func FindPKCS11Lib() (lib, pin, label string, err error) {
	return "", "", "", errors.New("pkcs11 not included in build. Use: go build -tags pkcs11")
}
