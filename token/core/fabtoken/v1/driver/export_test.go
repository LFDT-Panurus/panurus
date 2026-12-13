/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

// The aliases below expose unexported identifiers to the package's external tests.

type (
	// Driver exposes tokenDriver.
	Driver = tokenDriver
	// ValidatorDriver exposes validatorDriver.
	ValidatorDriver = validatorDriver
	// PublicParamsDeserializer exposes publicParamsDeserializer.
	PublicParamsDeserializer = publicParamsDeserializer
)

// NewEIDRHDeserializer returns an eidrhDeserializer that does not check x509 owners against
// the x509 owner roots of the public parameters.
func NewEIDRHDeserializer() *eidrhDeserializer {
	return newEIDRHDeserializer(nil)
}
