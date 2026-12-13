/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package audit

import (
	"context"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"go.opentelemetry.io/otel/trace"
)

// Aliases for the external tests of this package.

type (
	ActionDeserializer  = actionDeserializer
	AuditorWrapper      = auditorWrapper
	InspectableData     = inspectableData
	InspectableIdentity = inspectableIdentity
	InspectableToken    = inspectableToken
)

var (
	InspectIdentity     = inspectIdentity
	InspectOutput       = inspectOutput
	NewAuditorWrapper   = newAuditorWrapper
	NewInspectableToken = newInspectableToken
)

// auditorWrapper wraps the generic auditor with zkatdlog-specific helper methods.
type auditorWrapper struct {
	*Auditor
	InfoMatcher    InfoMatcher
	PedersenParams []*math.G1
	Curve          *math.Curve
}

// newAuditorWrapper creates a wrapper around the auditor with helper methods.
func newAuditorWrapper(logger logging.Logger, tracer trace.Tracer, infoMatcher InfoMatcher, pp []*math.G1, c *math.Curve, precision uint64, issuers []driver.Identity) *auditorWrapper {
	return &auditorWrapper{
		Auditor:        NewAuditor(logger, tracer, infoMatcher, pp, c, precision, issuers),
		InfoMatcher:    infoMatcher,
		PedersenParams: pp,
		Curve:          c,
	}
}

// InspectOutput is a convenience method that wraps the standalone inspectOutput function.
func (a *auditorWrapper) InspectOutput(ctx context.Context, output *inspectableToken, index int) error {
	return inspectOutput(ctx, a.InfoMatcher, a.PedersenParams, a.Curve, output, index)
}

// InspectIdentity is a convenience method that wraps the standalone inspectIdentity function.
func (a *auditorWrapper) InspectIdentity(ctx context.Context, matcher InfoMatcher, identity *inspectableIdentity, index int) error {
	return inspectIdentity(ctx, matcher, identity, index)
}
