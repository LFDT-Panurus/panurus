/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package nfttx

//go:generate counterfeiter -test -o fake_query_service_test.go -fake-name QueryService . QueryService
//go:generate counterfeiter -o fake_vault_test.go -fake-name FakeVault . vault
//go:generate counterfeiter -o fake_selector_test.go -fake-name FakeSelector . selector
//go:generate counterfeiter -test -o fake_view_context_test.go -fake-name Context github.com/hyperledger-labs/fabric-smart-client/platform/view/view.Context
