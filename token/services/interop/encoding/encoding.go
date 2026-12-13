/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package encoding

import (
	"encoding/base64"
	"encoding/hex"
	"strconv"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

const (
	None Encoding = iota
	Base64
	Hex
	maxEncoding
)

var (
	encodings = make([]func() EncodingFunc, maxEncoding)
)

type EncodingFunc interface {
	EncodeToString(src []byte) string
}

type Encoding uint

func (e Encoding) EncodingFunc() Encoding {
	return e
}

func (e Encoding) String() string {
	switch e {
	case None:
		return "None"
	case Base64:
		return "Base64"
	case Hex:
		return "Hex"
	default:
		return "unknown Encoding value " + strconv.FormatUint(uint64(e), 10)
	}
}

// New returns a new Encoding.Encoding calculating the given Encoding function. New returns nil
// if the Encoding function is not linked into the binary.
func (e Encoding) New() EncodingFunc {
	if e < maxEncoding {
		f := encodings[e]
		if f != nil {
			return f()
		}
	}
	logger.Errorf("requested Encoding function %s is unavailable", strconv.FormatUint(uint64(e), 10))

	return nil
}

// Available reports whether the given Encoding function is linked into the binary.
func (e Encoding) Available() bool {
	return e < maxEncoding && encodings[e] != nil
}

// registerEncoding registers a function that returns a new instance of the given
// Encoding function. This is intended to be called from the init function in
// packages that implement Encoding functions.
func registerEncoding(e Encoding, f func() EncodingFunc) error {
	if e >= maxEncoding {
		return errors.New("RegisterEncoding of unknown Encoding function")
	}
	encodings[e] = f

	return nil
}

func init() {
	noneEncoding := &noneEncoding{}
	if err := registerEncoding(None, func() EncodingFunc {
		return noneEncoding
	}); err != nil {
		panic(err)
	}

	if err := registerEncoding(Base64, func() EncodingFunc {
		return base64.StdEncoding
	}); err != nil {
		panic(err)
	}
	hexEncoding := &hexEncoding{}
	if err := registerEncoding(Hex, func() EncodingFunc {
		return hexEncoding
	}); err != nil {
		panic(err)
	}
}

type hexEncoding struct{}

func (h hexEncoding) EncodeToString(src []byte) string {
	return hex.EncodeToString(src)
}

type noneEncoding struct{}

func (n noneEncoding) EncodeToString(src []byte) string {
	return string(src)
}
