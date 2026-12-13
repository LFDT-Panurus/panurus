/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package role

// Unexported identifiers that the external test package uses.
type AnonymousOwnerWallet = anonymousOwnerWallet
type IssuerWallet = issuerWallet
type LongTermOwnerWallet = longTermOwnerWallet

var NewAnonymousOwnerWallet = newAnonymousOwnerWallet
var NewAuditorWallet = newAuditorWallet
var NewIssuerWallet = newIssuerWallet
var NewLongTermOwnerWallet = newLongTermOwnerWallet
var NewRecipientDataCache = newRecipientDataCache
var NewRegistry = newRegistry

type RecipientDataBackendFunc = recipientDataBackendFunc
type RecipientDataCache = recipientDataCache
