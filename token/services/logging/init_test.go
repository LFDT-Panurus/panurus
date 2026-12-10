/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package logging

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// replaceLongestFirst applies replacements the way FSC applies its replacers: the longest
// key wins where several match at the same position.
func replaceLongestFirst(s string, replacements map[string]string) string {
	keys := slices.SortedFunc(maps.Keys(replacements), func(a, b string) int { return len(b) - len(a) })
	oldnew := make([]string, 0, 2*len(keys))
	for _, k := range keys {
		oldnew = append(oldnew, k, replacements[k])
	}

	return strings.NewReplacer(oldnew...).Replace(s)
}

// TestNameReplacementsKeepMovedPackageNames checks that a package moved under token/internal
// or x/ keeps the metric, tracer and logger names of its old path, and that the other packages
// keep the plain "panurus" prefix.
func TestNameReplacementsKeepMovedPackageNames(t *testing.T) {
	cases := []struct {
		pkg  string
		want string
	}{
		{"github.com/LFDT-Panurus/panurus/token/internal/selector/sherdlock", "panurus/services/selector/sherdlock"},
		{"github.com/LFDT-Panurus/panurus/token/internal/selector/simple/inmemory", "panurus/services/selector/simple/inmemory"},
		{"github.com/LFDT-Panurus/panurus/x/token/services/certifier/interactive", "panurus/services/certifier/interactive"},
		{"github.com/LFDT-Panurus/panurus/token/internal/util", "panurus/internal/util"},
		{"github.com/LFDT-Panurus/panurus/token/services/ttx", "panurus/services/ttx"},
	}
	for _, sep := range []string{"_", loggerNameSeparator} {
		r := nameReplacements(sep)
		for _, c := range cases {
			got := replaceLongestFirst(strings.ReplaceAll(c.pkg, "/", sep), r)
			assert.Equal(t, strings.ReplaceAll(c.want, "/", sep), got, "package %s, separator %q", c.pkg, sep)
		}
	}
}
