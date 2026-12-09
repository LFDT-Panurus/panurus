/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package regression_test

import (
	"encoding/base64"
	"encoding/json"
	"path"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	testing2 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/internal/testutils"
	"github.com/stretchr/testify/require"
)

// TestPreFiatShamirProofsAreRejected checks the deliberate wire-format break of the compositional
// Fiat-Shamir change (#2818): requests whose proofs were produced before it, when sub-proofs seeded
// their own transcripts, must be refused by the current validator.
//
// testdata/pre-fiatshamir holds a few valid requests of each kind carrying a zero-knowledge proof,
// taken from the regression vectors of upstream main before the change, together with the
// public parameters they were produced with. The same requests passed validation there.
func TestPreFiatShamirProofsAreRejected(t *testing.T) {
	t.Parallel()

	for _, dir := range []string{
		path.Join("testdata", "pre-fiatshamir", "ipa", "32-BN254"),
		path.Join("testdata", "pre-fiatshamir", "csp", "32-BN254"),
	} {
		t.Run(dir, func(t *testing.T) {
			t.Parallel()

			paramsData, err := testDataFS.ReadFile(path.Join(dir, "params.txt"))
			require.NoError(t, err)
			ppRaw, err := base64.StdEncoding.DecodeString(string(paramsData))
			require.NoError(t, err)
			jsonData, err := testDataFS.ReadFile(path.Join(dir, "testdata.json"))
			require.NoError(t, err)
			var cases map[string]testing2.TestCase
			require.NoError(t, json.Unmarshal(jsonData, &cases))
			require.NotEmpty(t, cases)

			_, tokenValidator, err := tokenServicesFactory(ppRaw)
			require.NoError(t, err)

			for key, tc := range cases {
				t.Run(key, func(t *testing.T) {
					reqRaw, err := base64.StdEncoding.DecodeString(tc.ReqRaw)
					require.NoError(t, err)
					_, _, err = tokenValidator.UnmarshallAndVerifyWithMetadata(
						t.Context(), &fakeLedger{}, token.RequestAnchor(tc.TxID), reqRaw,
					)
					require.Error(t, err, "a proof produced before the change must be refused")
					// it must fail on its zero-knowledge proof (for transfers, on the TypeAndSum
					// challenge, the first proof verified), not for an unrelated reason
					require.Regexp(t, `invalid (issue|transfer) proof`, err.Error())
				})
			}
		})
	}
}
