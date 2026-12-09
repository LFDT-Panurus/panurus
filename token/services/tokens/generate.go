/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tokens

// Internal interfaces
//go:generate counterfeiter -test -o fake_tms_provider_test.go . TMSProvider
//go:generate counterfeiter -test -o fake_network_provider_test.go . NetworkProvider
//go:generate counterfeiter -test -o fake_metadata_test.go . MetaData
//go:generate counterfeiter -test -o fake_cache_test.go . Cache

// External and shared interfaces
//go:generate counterfeiter -test -o fake_vault_test.go github.com/LFDT-Panurus/panurus/token/driver.Vault
//go:generate counterfeiter -test -o fake_query_engine_test.go github.com/LFDT-Panurus/panurus/token/driver.QueryEngine
//go:generate counterfeiter -test -o fake_authorization_test.go github.com/LFDT-Panurus/panurus/token/driver.Authorization
//go:generate counterfeiter -test -o fake_public_params_manager_test.go github.com/LFDT-Panurus/panurus/token/driver.PublicParamsManager
//go:generate counterfeiter -test -o fake_network_test.go github.com/LFDT-Panurus/panurus/token/services/network/driver.Network
//go:generate counterfeiter -test -o fake_publisher_test.go github.com/hyperledger-labs/fabric-smart-client/platform/view/services/events.Publisher
//go:generate counterfeiter -test -o fake_token_store_test.go github.com/LFDT-Panurus/panurus/token/services/storage/db/driver.TokenStore
//go:generate counterfeiter -test -o fake_token_store_transaction_test.go github.com/LFDT-Panurus/panurus/token/services/storage/db/driver.TokenStoreTransaction
//go:generate counterfeiter -test -o fake_service_provider_test.go github.com/LFDT-Panurus/panurus/token.ServiceProvider
//go:generate counterfeiter -test -o fake_store_service_manager_test.go github.com/LFDT-Panurus/panurus/token/services/storage/tokendb.StoreServiceManager
//go:generate counterfeiter -test -o fake_query_service_test.go github.com/LFDT-Panurus/panurus/token.QueryService
