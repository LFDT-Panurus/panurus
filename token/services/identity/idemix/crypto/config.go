/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"bytes"
	"os"
	"path/filepath"

	idemixmsp "github.com/IBM/idemix/msp"
	idemixconfig "github.com/IBM/idemix/msp/config"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/json"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto/protos-go/config"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
)

type (
	Config                   = config.IdemixConfig
	SerializedIdemixIdentity = config.SerializedIdemixIdentity
)

const (
	ExtraPathElement = "msp"

	ProtobufProtocolVersionV1 uint64 = 1
)

// SignerConfig contains the crypto material to set up an idemix signing identity
type SignerConfig struct {
	// Cred represents the serialized idemix credential of the default signer
	Cred []byte `json:"Cred,omitempty" protobuf:"bytes,1,opt,name=Cred,proto3"`
	// Sk is the secret key of the default signer, corresponding to credential Cred
	Sk []byte `json:"Sk,omitempty" protobuf:"bytes,2,opt,name=Sk,proto3"`
	// OrganizationalUnitIdentifier defines the organizational unit the default signer is in
	OrganizationalUnitIdentifier string `json:"organizational_unit_identifier,omitempty" protobuf:"bytes,3,opt,name=organizational_unit_identifier,json=organizationalUnitIdentifier"`
	// Role defines whether the default signer is admin, member, peer, or client
	Role int32 `json:"role,omitempty" protobuf:"varint,4,opt,name=role,json=role"`
	// EnrollmentID contains the enrollment id of this signer
	EnrollmentID string `json:"enrollment_id,omitempty" protobuf:"bytes,5,opt,name=enrollment_id,json=enrollmentId"`
	// CRI contains a serialized CredentialRevocationInformation
	CredentialRevocationInformation []byte `json:"credential_revocation_information,omitempty" protobuf:"bytes,6,opt,name=credential_revocation_information,json=credentialRevocationInformation,proto3"`
	// RevocationHandle is the handle used to single out this credential and determine its revocation status
	RevocationHandle string `json:"revocation_handle,omitempty" protobuf:"bytes,7,opt,name=revocation_handle,json=revocationHandle,proto3"`
	// CurveID specifies the name of the Idemix curve to use, defaults to 'amcl.Fp256bn'
	CurveID string `json:"curveID,omitempty" protobuf:"bytes,8,opt,name=curve_id,json=curveID"`
	// Schema contains the version of the schema used by this credential
	Schema string `json:"schema,omitempty" protobuf:"bytes,9,opt,name=schema,json=schema"`
}

const (
	// ConfigDirUser is the directory name containing user-specific configuration.
	ConfigDirUser = "user"
	// ConfigFileSigner is the filename for the signer configuration.
	ConfigFileSigner = "SignerConfig"
	// ConfigFileFabricCARevocationPublicKey is the filename of the revocation public key in the Fabric-CA layout.
	ConfigFileFabricCARevocationPublicKey = "IssuerRevocationPublicKey"
)

// ReadFile reads the contents of a file and returns it as a byte slice.
func ReadFile(file string) ([]byte, error) {
	fileCont, err := os.ReadFile(file)
	if err != nil {
		return nil, errors.Wrapf(err, "could not read file %s", file)
	}

	return fileCont, nil
}

// readOptionalFile returns nil, nil if the file does not exist; any other read error is returned.
func readOptionalFile(file string) ([]byte, error) {
	fileCont, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}

		return nil, errors.Wrapf(err, "could not read file %s", file)
	}

	return fileCont, nil
}

// NewConfig creates a new Idemix configuration by reading the issuer public key
// and signer configuration from the specified directory.
func NewConfig(dir string) (*Config, error) {
	ipkBytes, err := ReadFile(filepath.Join(dir, idemixmsp.IdemixConfigDirMsp, idemixmsp.IdemixConfigFileIssuerPublicKey))
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read issuer public key file")
	}

	return NewConfigWithIPK(ipkBytes, dir, true)
}

// NewConfigWithIPK creates a new Idemix config with the provided issuer public key.
// Tries both direct path and path with "msp" element.
func NewConfigWithIPK(issuerPublicKey []byte, dir string, ignoreVerifyOnlyWallet bool) (*Config, error) {
	conf, err := newConfigWithIPK(issuerPublicKey, dir, ignoreVerifyOnlyWallet)
	if err != nil {
		logger.Debugf("failed reading idemix configuration from [%s]: [%s], try adding extra path element...", dir, err)
		// Try with ExtraPathElement
		var err2 error
		conf, err2 = newConfigWithIPK(issuerPublicKey, filepath.Join(dir, ExtraPathElement), ignoreVerifyOnlyWallet)
		if err2 != nil {
			return nil, errors.Wrapf(errors.Join(err, err2), "failed reading idemix configuration from [%s] and with extra path element", dir)
		}

		return conf, nil
	}

	// If no signer config was found directly under dir, also probe <dir>/msp so the documented
	// <dir>/msp/user/SignerConfig layout resolves instead of returning a signer-less config.
	if conf.Signer == nil {
		if conf2, err2 := newConfigWithIPK(issuerPublicKey, filepath.Join(dir, ExtraPathElement), ignoreVerifyOnlyWallet); err2 == nil && conf2.Signer != nil {
			return conf2, nil
		}
	}

	return conf, nil
}

// newConfigWithIPK loads config in standard Idemix or Fabric-CA format.
func newConfigWithIPK(issuerPublicKey []byte, dir string, ignoreVerifyOnlyWallet bool) (*Config, error) {
	config, err := NewIdemixConfig(issuerPublicKey, dir, ignoreVerifyOnlyWallet)
	if err != nil {
		// load it using the fabric-ca format
		config2, err2 := NewFabricCAIdemixConfig(issuerPublicKey, dir)
		if err2 != nil {
			return nil, errors.Wrapf(err2, "cannot get idemix config from [%s]: [%s]", dir, err)
		}
		config = config2
	}

	return config, nil
}

// NewIdemixConfig returns the configuration for Idemix
func NewIdemixConfig(issuerPublicKey []byte, dir string, ignoreVerifyOnlyWallet bool) (*Config, error) {
	signerConfigPath := filepath.Join(dir, idemixmsp.IdemixConfigDirUser, idemixmsp.IdemixConfigFileSigner)
	if ignoreVerifyOnlyWallet {
		logger.Debugf("check the existence of SignerConfigFull")
		// check if `SignerConfigFull` exists, if yes, use that file
		path := filepath.Join(dir, idemixmsp.IdemixConfigDirUser, SignerConfigFull)
		_, err := os.Stat(path)
		if err == nil {
			logger.Debugf("SignerConfigFull found, use it")
			signerConfigPath = path
		}
	}
	var signer *config.IdemixSignerConfig
	signerBytes, err := readOptionalFile(signerConfigPath)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read signer config at [%s]", signerConfigPath)
	}
	if len(signerBytes) != 0 {
		signer, err = unmarshalIdemixSignerConfig(signerBytes)
		if err != nil {
			return nil, err
		}
	}

	revocationPKPath := filepath.Join(dir, idemixmsp.IdemixConfigDirMsp, idemixmsp.IdemixConfigFileRevocationPublicKey)
	revocationPK, err := readOptionalFile(revocationPKPath)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read revocation public key at [%s]", revocationPKPath)
	}

	return assembleConfig(issuerPublicKey, signer, revocationPK)
}

// unmarshalIdemixSignerConfig decodes a signer config written by idemix tooling (e.g. idemixgen).
// The file uses idemix's IdemixMSPSignerConfig, whose field numbers differ from the Panurus
// IdemixSignerConfig (field 8 is curve_id there, ski here), so it must not be decoded directly.
func unmarshalIdemixSignerConfig(raw []byte) (*config.IdemixSignerConfig, error) {
	si := &idemixconfig.IdemixMSPSignerConfig{}
	if err := proto.Unmarshal(raw, si); err != nil {
		return nil, errors.Wrapf(err, "failed to unmarshal idemix signer config")
	}

	return &config.IdemixSignerConfig{
		Cred:                            si.Cred,
		Sk:                              si.Sk,
		OrganizationalUnitIdentifier:    si.OrganizationalUnitIdentifier,
		Role:                            si.Role,
		EnrollmentId:                    si.EnrollmentId,
		CredentialRevocationInformation: si.CredentialRevocationInformation,
		RevocationHandle:                si.RevocationHandle,
		Schema:                          si.Schema,
	}, nil
}

// NewFabricCAIdemixConfig creates a new config from Fabric-CA files (JSON format).
func NewFabricCAIdemixConfig(issuerPublicKey []byte, dir string) (*Config, error) {
	var signer *config.IdemixSignerConfig
	path := filepath.Join(dir, ConfigDirUser, ConfigFileSigner)
	signerBytes, err := readOptionalFile(path)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read the content of signer config at [%s]", path)
	}
	if signerBytes != nil {
		// signerBytes is a json structure, convert it to protobuf
		si := &SignerConfig{}
		if err := json.Unmarshal(signerBytes, si); err != nil {
			return nil, errors.Wrapf(err, "failed to json unmarshal signer config read at [%s]", path)
		}
		signer = &config.IdemixSignerConfig{
			Cred:                            si.Cred,
			Sk:                              si.Sk,
			OrganizationalUnitIdentifier:    si.OrganizationalUnitIdentifier,
			Role:                            si.Role,
			EnrollmentId:                    si.EnrollmentID,
			CredentialRevocationInformation: si.CredentialRevocationInformation,
			RevocationHandle:                si.RevocationHandle,
			Schema:                          si.Schema,
		}
	}

	revocationPKPath := filepath.Join(dir, ConfigFileFabricCARevocationPublicKey)
	revocationPK, err := readOptionalFile(revocationPKPath)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read revocation public key at [%s]", revocationPKPath)
	}

	return assembleConfig(issuerPublicKey, signer, revocationPK)
}

// NewConfigFromRaw creates config from protobuf bytes and validates it.
func NewConfigFromRaw(issuerPublicKey []byte, configRaw []byte) (*Config, error) {
	config := &config.IdemixConfig{}
	if err := proto.Unmarshal(configRaw, config); err != nil {
		return nil, errors.Wrapf(err, "failed to unmarshal idemix config of PK [%s]", utils.Hashable(issuerPublicKey))
	}
	// match public keys
	if !bytes.Equal(issuerPublicKey, config.Ipk) {
		return nil, errors.Errorf("public key does not match [%s]=[%s]", utils.Hashable(config.Ipk), utils.Hashable(issuerPublicKey))
	}
	// match version, supported are: ProtobufProtocolVersionV1
	if config.Version != ProtobufProtocolVersionV1 {
		return nil, errors.Errorf("unsupported protocol version: %d", config.Version)
	}

	return config, nil
}

// assembleConfig constructs an IdemixConfig from the issuer public key, signer configuration,
// and (optional) revocation public key.
func assembleConfig(issuerPublicKey []byte, signer *config.IdemixSignerConfig, revocationPK []byte) (*Config, error) {
	idemixConfig := &config.IdemixConfig{
		Version:      ProtobufProtocolVersionV1,
		Ipk:          issuerPublicKey,
		Signer:       signer,
		RevocationPk: revocationPK,
	}

	return idemixConfig, nil
}
