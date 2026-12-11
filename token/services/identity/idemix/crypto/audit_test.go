/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"context"
	"testing"

	idemix "github.com/IBM/idemix/bccsp/types"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/schema"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

//go:generate counterfeiter -o fake_bccsp_test.go -fake-name BCCSP github.com/IBM/idemix/bccsp/types.BCCSP
//go:generate counterfeiter -o fake_key_test.go -fake-name Key github.com/IBM/idemix/bccsp/types.Key
//go:generate counterfeiter -o fake_schema_manager_test.go -fake-name SchemaManager github.com/LFDT-Panurus/panurus/token/services/identity/idemix/schema.Manager

// TestAuditInfo_Serialization verifies AuditInfo serialization and deserialization.
func TestAuditInfo_Serialization(t *testing.T) {
	auditInfo := &AuditInfo{
		Attributes: [][]byte{
			[]byte("attr1"),
			[]byte("attr2"),
			[]byte("enrollment-id"),
			[]byte("revocation-handle"),
		},
		Schema: "test-schema",
	}

	// Test Bytes() serialization
	bytes, err := auditInfo.Bytes()
	require.NoError(t, err)
	assert.NotNil(t, bytes)
	assert.NotEmpty(t, bytes)

	// Test FromBytes() round-trip
	newAuditInfo := &AuditInfo{}
	err = newAuditInfo.FromBytes(bytes)
	require.NoError(t, err)
	assert.Equal(t, auditInfo.Schema, newAuditInfo.Schema)
	assert.Len(t, auditInfo.Attributes, len(newAuditInfo.Attributes))
	for i := range auditInfo.Attributes {
		assert.Equal(t, auditInfo.Attributes[i], newAuditInfo.Attributes[i])
	}

	// Test FromBytes() with invalid JSON
	err = newAuditInfo.FromBytes([]byte("invalid json"))
	require.Error(t, err)

	// Test FromBytes() with empty JSON
	err = newAuditInfo.FromBytes([]byte("{}"))
	require.NoError(t, err)
}

// TestAuditInfo_Accessors verifies EnrollmentID and RevocationHandle accessors.
func TestAuditInfo_Accessors(t *testing.T) {
	auditInfo := &AuditInfo{
		Attributes: [][]byte{
			[]byte("attr0"),
			[]byte("attr1"),
			[]byte("test-enrollment-id"),
			[]byte("test-revocation-handle"),
		},
	}

	assert.Equal(t, "test-enrollment-id", auditInfo.EnrollmentID())
	assert.Equal(t, "test-revocation-handle", auditInfo.RevocationHandle())
}

// TestDeserializeAuditInfo verifies audit info deserialization and error handling.
func TestDeserializeAuditInfo(t *testing.T) {
	t.Run("Valid audit info", func(t *testing.T) {
		original := &AuditInfo{
			Attributes: [][]byte{
				[]byte("attr1"),
				[]byte("attr2"),
				[]byte("enrollment-id"),
				[]byte("revocation-handle"),
			},
			Schema:          "test-schema",
			EidNymAuditData: &idemix.AttrNymAuditData{},
			RhNymAuditData:  &idemix.AttrNymAuditData{},
		}

		bytes, err := original.Bytes()
		require.NoError(t, err)

		result, err := DeserializeAuditInfo(bytes)
		require.NoError(t, err)
		assert.NotNil(t, result)
		assert.Equal(t, original.Schema, result.Schema)
		assert.Len(t, original.Attributes, len(result.Attributes))
		for i := range original.Attributes {
			assert.Equal(t, original.Attributes[i], result.Attributes[i])
		}
	})

	t.Run("Invalid JSON", func(t *testing.T) {
		_, err := DeserializeAuditInfo([]byte("invalid json"))
		require.Error(t, err)
	})

	t.Run("Empty attributes", func(t *testing.T) {
		auditInfo := &AuditInfo{Attributes: [][]byte{}, Schema: "test-schema"}
		bytes, err := auditInfo.Bytes()
		require.NoError(t, err)

		_, err = DeserializeAuditInfo(bytes)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected at least")
	})

	// DeserializeAuditInfo now rejects any Attributes slice shorter than the
	// four entries EnrollmentID/RevocationHandle unconditionally index into,
	// instead of deserializing successfully and panicking later the moment
	// EnrollmentID() or RevocationHandle() is called.
	t.Run("Attributes present but too few - rejected at deserialize time", func(t *testing.T) {
		auditInfo := &AuditInfo{Attributes: [][]byte{[]byte("only-one-attribute")}, Schema: "test-schema"}
		bytes, err := auditInfo.Bytes()
		require.NoError(t, err)

		result, err := DeserializeAuditInfo(bytes)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected at least")
		assert.Nil(t, result)
	})

	t.Run("Three attributes - still rejected, one short of the required four", func(t *testing.T) {
		auditInfo := &AuditInfo{
			Attributes: [][]byte{[]byte("attr0"), []byte("attr1"), []byte("enrollment-id")},
			Schema:     "test-schema",
		}
		bytes, err := auditInfo.Bytes()
		require.NoError(t, err)

		result, err := DeserializeAuditInfo(bytes)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected at least")
		assert.Nil(t, result)
	})

	// DeserializeAuditInfo also now rejects a full four-element Attributes
	// slice if EidNymAuditData/RhNymAuditData are absent, instead of
	// deserializing successfully and nil-pointer-dereferencing later inside
	// Match().
	t.Run("Full attributes but nil EidNymAuditData - rejected at deserialize time", func(t *testing.T) {
		auditInfo := &AuditInfo{
			Attributes: [][]byte{
				[]byte("attr0"),
				[]byte("attr1"),
				[]byte("enrollment-id"),
				[]byte("revocation-handle"),
			},
			Schema:         "test-schema",
			RhNymAuditData: &idemix.AttrNymAuditData{},
		}
		bytes, err := auditInfo.Bytes()
		require.NoError(t, err)

		result, err := DeserializeAuditInfo(bytes)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "EID nym audit data")
		assert.Nil(t, result)
	})

	t.Run("Full attributes but nil RhNymAuditData - rejected at deserialize time", func(t *testing.T) {
		auditInfo := &AuditInfo{
			Attributes: [][]byte{
				[]byte("attr0"),
				[]byte("attr1"),
				[]byte("enrollment-id"),
				[]byte("revocation-handle"),
			},
			Schema:          "test-schema",
			EidNymAuditData: &idemix.AttrNymAuditData{},
		}
		bytes, err := auditInfo.Bytes()
		require.NoError(t, err)

		result, err := DeserializeAuditInfo(bytes)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "RH nym audit data")
		assert.Nil(t, result)
	})
}

// TestAuditInfo_Match verifies identity proof matching against audit info
// with various failing cases and with a successful match.
func TestAuditInfo_Match(t *testing.T) {
	// Helper to create identity bytes
	createIdentity := func() []byte {
		serialized := &SerializedIdemixIdentity{
			NymPublicKey: []byte("fake-nym-key"),
			Proof:        []byte("fake-proof"),
			Schema:       "test-schema",
		}
		identityBytes, _ := proto.Marshal(serialized)

		return identityBytes
	}

	// Helper to create base audit info
	createAuditInfo := func() *AuditInfo {
		return &AuditInfo{
			Attributes: [][]byte{
				[]byte("attr0"),
				[]byte("attr1"),
				[]byte("enrollment-id"),
				[]byte("revocation-handle"),
			},
			Schema: "test-schema",
		}
	}

	t.Run("Invalid protobuf identity", func(t *testing.T) {
		auditInfo := createAuditInfo()
		err := auditInfo.Match(context.Background(), []byte("invalid protobuf"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "could not deserialize a SerializedIdemixIdentity")
	})

	t.Run("SchemaManager errors", func(t *testing.T) {
		tests := []struct {
			name           string
			setupMock      func(*SchemaManager, *BCCSP)
			setupAuditInfo func(*AuditInfo)
			expectedError  string
		}{
			{
				name: "EidNymAuditOpts error",
				setupMock: func(sm *SchemaManager, _ *BCCSP) {
					// force sm.EidNymAuditOpts(..) called by Match to return this error pair
					sm.EidNymAuditOptsReturns(nil, errors.New("schema error"))
				},
				setupAuditInfo: func(ai *AuditInfo) {},
				expectedError:  "error while getting an EidNymAuditOpts",
			},
			{
				name: "RhNymAuditOpts error",
				setupMock: func(sm *SchemaManager, csp *BCCSP) {
					// force sm.EidNymAuditOpts(..) called by Match to return this pair
					sm.EidNymAuditOptsReturns(&idemix.EidNymAuditOpts{EidIndex: 2, EnrollmentID: "enrollment-id"}, nil)
					// force sm.RhNymAuditOpts(..) called by Match to return this error pair
					sm.RhNymAuditOptsReturns(nil, errors.New("rh schema error"))
					// force csp.Verify called by Match to verify true with err=nil
					csp.VerifyReturns(true, nil)
				},
				setupAuditInfo: func(ai *AuditInfo) {
					ai.EidNymAuditData = &idemix.AttrNymAuditData{}
					ai.RhNymAuditData = &idemix.AttrNymAuditData{}
				},
				expectedError: "error while getting a RhNymAuditOpts",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				mockCsp := &BCCSP{}
				mockSchemaManager := &SchemaManager{}
				tt.setupMock(mockSchemaManager, mockCsp)

				auditInfo := createAuditInfo()
				auditInfo.Csp = mockCsp
				auditInfo.IssuerPublicKey = &Key{}
				auditInfo.SchemaManager = mockSchemaManager
				tt.setupAuditInfo(auditInfo)

				err := auditInfo.Match(context.Background(), createIdentity())
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
			})
		}
	})

	// Match() itself still has no nil-check of its own: it trusts its caller
	// to have validated EidNymAuditData first. That validation now lives in
	// DeserializeAuditInfo/Validate, the boundary every production caller
	// routes attacker-controlled bytes through (see km.go's Info and
	// idemixnym's DeserializeAuditInfo). An AuditInfo built directly via a
	// struct literal, bypassing that boundary, is a misuse of the internal
	// API contract rather than a reachable attack, so Match still panics
	// here - this documents the contract, it does not indicate a live gap.
	t.Run("EidNymAuditData is nil - panics when the deserialize-time validation is bypassed", func(t *testing.T) {
		mockSchemaManager := &SchemaManager{}
		// force sm.EidNymAuditOpts(..) called by Match to return this valid pair
		mockSchemaManager.EidNymAuditOptsReturns(&idemix.EidNymAuditOpts{EidIndex: 2, EnrollmentID: "enrollment-id"}, nil)

		auditInfo := createAuditInfo()
		auditInfo.SchemaManager = mockSchemaManager
		auditInfo.EidNymAuditData = nil // cause Match to panic due to nil EidNymAuditData

		assert.Panics(t, func() {
			_ = auditInfo.Match(context.Background(), createIdentity())
		})
	})

	t.Run("BCCSP Verify errors and failures", func(t *testing.T) {
		tests := []struct {
			name           string
			setupMock      func(*BCCSP, *SchemaManager)
			setupAuditInfo func(*AuditInfo)
			expectedError  string
		}{
			{
				name: "EID verify error",
				setupMock: func(csp *BCCSP, sm *SchemaManager) {
					// force sm.EidNymAuditOpts(..) called by Match to return this valid pair
					sm.EidNymAuditOptsReturns(&idemix.EidNymAuditOpts{EidIndex: 2, EnrollmentID: "enrollment-id"}, nil)
					// force csp.Verify called by Match to verify false with this err
					csp.VerifyReturns(false, errors.New("verify failed"))
				},
				setupAuditInfo: func(ai *AuditInfo) {
					ai.EidNymAuditData = &idemix.AttrNymAuditData{}
				},
				expectedError: "error while verifying the nym eid",
			},
			{
				name: "EID verify returns false",
				setupMock: func(csp *BCCSP, sm *SchemaManager) {
					// force sm.EidNymAuditOpts(..) called by Match to return this valid pair
					sm.EidNymAuditOptsReturns(&idemix.EidNymAuditOpts{EidIndex: 2, EnrollmentID: "enrollment-id"}, nil)
					// force csp.Verify called by Match to verify false with err=nil
					csp.VerifyReturns(false, nil)
				},
				setupAuditInfo: func(ai *AuditInfo) {
					ai.EidNymAuditData = &idemix.AttrNymAuditData{}
				},
				expectedError: "invalid nym eid",
			},
			{
				name: "RH verify error",
				setupMock: func(csp *BCCSP, sm *SchemaManager) {
					// force sm.EidNymAuditOpts(..) called by Match to return this valid pair
					sm.EidNymAuditOptsReturns(&idemix.EidNymAuditOpts{EidIndex: 2, EnrollmentID: "enrollment-id"}, nil)
					// force sm.RhNymAuditOpts(..) called by Match to return this error pair
					sm.RhNymAuditOptsReturns(&idemix.RhNymAuditOpts{RhIndex: 3, RevocationHandle: "revocation-handle"}, nil)
					csp.VerifyReturnsOnCall(0, true, nil)                             // Audit EID verify result
					csp.VerifyReturnsOnCall(1, false, errors.New("rh verify failed")) // Audit RH verify result
				},
				setupAuditInfo: func(ai *AuditInfo) {
					ai.EidNymAuditData = &idemix.AttrNymAuditData{}
					ai.RhNymAuditData = &idemix.AttrNymAuditData{}
				},
				expectedError: "error while verifying the nym rh",
			},
			{
				name: "RH verify returns false",
				setupMock: func(csp *BCCSP, sm *SchemaManager) {
					sm.EidNymAuditOptsReturns(&idemix.EidNymAuditOpts{EidIndex: 2, EnrollmentID: "enrollment-id"}, nil)
					sm.RhNymAuditOptsReturns(&idemix.RhNymAuditOpts{RhIndex: 3, RevocationHandle: "revocation-handle"}, nil)
					csp.VerifyReturnsOnCall(0, true, nil)  // Audit EID verify result
					csp.VerifyReturnsOnCall(1, false, nil) // Audit RH verify result
				},
				setupAuditInfo: func(ai *AuditInfo) {
					ai.EidNymAuditData = &idemix.AttrNymAuditData{}
					ai.RhNymAuditData = &idemix.AttrNymAuditData{}
				},
				expectedError: "invalid nym rh",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				mockCsp := &BCCSP{}
				mockSchemaManager := &SchemaManager{}
				tt.setupMock(mockCsp, mockSchemaManager)

				auditInfo := createAuditInfo()
				auditInfo.Csp = mockCsp
				auditInfo.IssuerPublicKey = &Key{}
				auditInfo.SchemaManager = mockSchemaManager
				tt.setupAuditInfo(auditInfo)

				err := auditInfo.Match(context.Background(), createIdentity())
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
			})
		}
	})

	t.Run("Successful match", func(t *testing.T) {
		mockCsp := &BCCSP{}
		mockSchemaManager := &SchemaManager{}

		// help Match to pass: setup valid EidNymAuditOpts & RhNymAuditOpts and force Verify to accept
		mockSchemaManager.EidNymAuditOptsReturns(&idemix.EidNymAuditOpts{EidIndex: 2, EnrollmentID: "enrollment-id"}, nil)
		mockSchemaManager.RhNymAuditOptsReturns(&idemix.RhNymAuditOpts{RhIndex: 3, RevocationHandle: "revocation-handle"}, nil)
		mockCsp.VerifyReturns(true, nil)

		auditInfo := createAuditInfo()
		auditInfo.Csp = mockCsp
		auditInfo.IssuerPublicKey = &Key{}
		auditInfo.SchemaManager = mockSchemaManager
		auditInfo.EidNymAuditData = &idemix.AttrNymAuditData{}
		auditInfo.RhNymAuditData = &idemix.AttrNymAuditData{}

		err := auditInfo.Match(context.Background(), createIdentity())
		require.NoError(t, err)
		assert.Equal(t, 2, mockCsp.VerifyCallCount())
	})

	// Previously, Match() was reachable directly off attacker-controlled,
	// too-short Attributes and panicked inside the real (non-mock)
	// SchemaManager.EidNymAuditOpts, which indexes attrs[eidIdx]
	// unconditionally. DeserializeAuditInfo now rejects short Attributes
	// before any caller can reach Match with them at all.
	t.Run("Short Attributes rejected before Match is ever reachable", func(t *testing.T) {
		auditInfo := &AuditInfo{
			Attributes: [][]byte{[]byte("only-one-attribute")},
			Schema:     schema.DefaultSchema,
		}
		bytes, err := auditInfo.Bytes()
		require.NoError(t, err)

		result, err := DeserializeAuditInfo(bytes)
		require.Error(t, err)
		assert.Nil(t, result)
	})

	// Previously, DeserializeAuditInfo never validated that
	// EidNymAuditData/RhNymAuditData are present, so attacker JSON that
	// simply omits them (Go's encoding/json leaves the pointer fields nil)
	// passed deserialization even with a full 4-element Attributes slice,
	// then nil-pointer-dereferenced on a.EidNymAuditData.Rand inside Match().
	// DeserializeAuditInfo now rejects this input outright.
	t.Run("EidNymAuditData omitted from JSON rejected before Match is ever reachable", func(t *testing.T) {
		raw := []byte(`{"Attributes":[[0],[1],[101,105,100],[114,104]],"Schema":""}`)
		auditInfo, err := DeserializeAuditInfo(raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "EID nym audit data")
		assert.Nil(t, auditInfo)
	})
}
