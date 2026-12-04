/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import "github.com/LFDT-Panurus/panurus/token/services/utils"

// limitEntry is one key of token.validation.limits and its value.
type limitEntry struct {
	Key   string
	Value int
}

// SetValidationLimits sets the validator resource limits written to the configuration of every node
// (key token.validation.limits). Fields left at zero keep the default. Tests need it when they
// exceed a default limit, e.g. with signatures larger than 4 KiB.
func (t *Topology) SetValidationLimits(limits utils.ResourceLimits) *Topology {
	t.ValidationLimits = &limits

	return t
}

// limitEntries returns the non-zero fields of limits, keyed as the node configuration expects.
func limitEntries(limits *utils.ResourceLimits) []limitEntry {
	if limits == nil {
		return nil
	}
	all := []limitEntry{
		{"maxRequestBytes", limits.MaxRequestBytes},
		{"maxActions", limits.MaxActions},
		{"maxSignatures", limits.MaxSignatures},
		{"maxSignatureBytes", limits.MaxSignatureBytes},
		{"maxActionBytes", limits.MaxActionBytes},
		{"maxInputs", limits.MaxInputs},
		{"maxOutputs", limits.MaxOutputs},
		{"maxMetadataEntries", limits.MaxMetadataEntries},
		{"maxMetadataKeyBytes", limits.MaxMetadataKeyBytes},
		{"maxMetadataValueBytes", limits.MaxMetadataValueBytes},
		{"maxProofBytes", limits.MaxProofBytes},
		{"maxIdentityDepth", limits.MaxIdentityDepth},
		{"maxIdentityComponents", limits.MaxIdentityComponents},
	}
	entries := make([]limitEntry, 0, len(all))
	for _, e := range all {
		if e.Value != 0 {
			entries = append(entries, e)
		}
	}

	return entries
}
