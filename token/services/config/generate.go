/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package config

//go:generate counterfeiter -o ../../../internal/mock/token/services/config/mocks/provider.go -fake-name Provider . Provider
//go:generate counterfeiter -o ../../../internal/mock/token/services/config/mocks/validate_configuration.go -fake-name ValidateConfiguration . ValidateConfiguration
//go:generate counterfeiter -o ../../../internal/mock/token/services/config/mocks/validator.go -fake-name Validator . Validator
