/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package logging

import (
	"strings"

	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics/prometheus"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/tracing"
)

// modulePath is the import path of the token packages, whose prefix the metric, tracer and
// logger names replace with "panurus".
const modulePath = "github.com/LFDT-Panurus/panurus/token"

// movedPackages maps a package directory moved under token/internal to the directory it had
// before the move, both relative to token/. Metric, tracer and logger names are derived from
// the package path, so without this a move renames them: the entry keeps them as they were.
// See docs/development/metrics.md#names-of-internal-packages.
func movedPackages() map[string]string {
	return map[string]string{
		"internal/selector": "services/selector",
	}
}

// nameReplacements returns the replacements that turn a package path, with its segments
// joined by sep, into the name prefix the metric, tracer and logger names use.
func nameReplacements(sep string) map[string]string {
	join := func(path string) string { return strings.ReplaceAll(path, "/", sep) }
	r := map[string]string{join(modulePath): "panurus"}
	for moved, old := range movedPackages() {
		r[join(modulePath+"/"+moved)] = join("panurus/" + old)
	}

	return r
}

func init() {
	for s, replaceWith := range nameReplacements("_") {
		tracing.RegisterReplacer(s, replaceWith)
		prometheus.RegisterReplacer(s, replaceWith)
	}
}
