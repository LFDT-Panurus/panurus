/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tcc

import (
	"os"
	"strconv"

	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// Environment variables read by envResourceLimitsProvider. Each is optional; an unset variable
// leaves the corresponding driver.ResourceLimits field at zero, which WithDefaults then replaces
// with driver.DefaultResourceLimits().
const (
	envMaxRequestBytes   = "TOKEN_VALIDATION_MAX_REQUEST_BYTES"
	envMaxActions        = "TOKEN_VALIDATION_MAX_ACTIONS"
	envMaxSignatures     = "TOKEN_VALIDATION_MAX_SIGNATURES"
	envMaxSignatureBytes = "TOKEN_VALIDATION_MAX_SIGNATURE_BYTES"
	envMaxActionBytes    = "TOKEN_VALIDATION_MAX_ACTION_BYTES"

	envMaxInputs             = "TOKEN_VALIDATION_MAX_INPUTS"
	envMaxOutputs            = "TOKEN_VALIDATION_MAX_OUTPUTS"
	envMaxMetadataEntries    = "TOKEN_VALIDATION_MAX_METADATA_ENTRIES"
	envMaxMetadataKeyBytes   = "TOKEN_VALIDATION_MAX_METADATA_KEY_BYTES"
	envMaxMetadataValueBytes = "TOKEN_VALIDATION_MAX_METADATA_VALUE_BYTES"

	envMaxProofBytes = "TOKEN_VALIDATION_MAX_PROOF_BYTES"

	envMaxIdentityDepth      = "TOKEN_VALIDATION_MAX_IDENTITY_DEPTH"
	envMaxIdentityComponents = "TOKEN_VALIDATION_MAX_IDENTITY_COMPONENTS"
)

// envResourceLimitsProvider resolves driver.ResourceLimits from environment variables, overlaying
// driver.DefaultResourceLimits() onto any variable that is unset. It is the implementation used
// by the standalone Fabric chaincode process (cmd/main.go), which has no config service wired.
type envResourceLimitsProvider struct {
	// Getenv defaults to os.Getenv; overridable for tests.
	Getenv func(key string) string
}

// NewEnvResourceLimitsProvider returns a driver.ResourceLimitsProvider backed by environment
// variables.
func NewEnvResourceLimitsProvider() *envResourceLimitsProvider {
	return &envResourceLimitsProvider{Getenv: os.Getenv}
}

// ResourceLimits implements driver.ResourceLimitsProvider.
func (p *envResourceLimitsProvider) ResourceLimits() (utils.ResourceLimits, error) {
	getenv := p.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}

	var l utils.ResourceLimits
	fields := []struct {
		env string
		dst *int
	}{
		{envMaxRequestBytes, &l.MaxRequestBytes},
		{envMaxActions, &l.MaxActions},
		{envMaxSignatures, &l.MaxSignatures},
		{envMaxSignatureBytes, &l.MaxSignatureBytes},
		{envMaxActionBytes, &l.MaxActionBytes},
		{envMaxInputs, &l.MaxInputs},
		{envMaxOutputs, &l.MaxOutputs},
		{envMaxMetadataEntries, &l.MaxMetadataEntries},
		{envMaxMetadataKeyBytes, &l.MaxMetadataKeyBytes},
		{envMaxMetadataValueBytes, &l.MaxMetadataValueBytes},
		{envMaxProofBytes, &l.MaxProofBytes},
		{envMaxIdentityDepth, &l.MaxIdentityDepth},
		{envMaxIdentityComponents, &l.MaxIdentityComponents},
	}
	for _, f := range fields {
		raw := getenv(f.env)
		if raw == "" {
			continue
		}
		v, err := strconv.Atoi(raw)
		if err != nil {
			return utils.ResourceLimits{}, errors.Wrapf(err, "invalid value [%s] for environment variable [%s]", raw, f.env)
		}
		*f.dst = v
	}

	return l.WithDefaults(), nil
}
