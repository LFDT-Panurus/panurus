/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package logging_test

import (
	"context"
	"log/slog"
	"testing"

	fsclogging "github.com/hyperledger-labs/fabric-smart-client/pkg/logging"

	"github.com/LFDT-Panurus/panurus/token/services/logging"
)

// nameHandler records the value of the "logger" attribute of every record it handles.
type nameHandler struct {
	attrs []slog.Attr
	names *[]string
}

func (h nameHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h nameHandler) Handle(_ context.Context, r slog.Record) error {
	record := func(a slog.Attr) bool {
		if a.Key == "logger" {
			*h.names = append(*h.names, a.Value.String())
		}

		return true
	}
	for _, a := range h.attrs {
		record(a)
	}
	r.Attrs(record)

	return nil
}

func (h nameHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return nameHandler{attrs: append(append([]slog.Attr{}, h.attrs...), attrs...), names: h.names}
}

func (h nameHandler) WithGroup(string) slog.Handler { return h }

// loggerName returns the name that l logs under. It sets the FSC handler for the
// duration of the call, so a test that uses it must not run in parallel.
func loggerName(t *testing.T, l logging.Logger) string {
	t.Helper()
	var names []string
	fsclogging.SetHandler(nameHandler{names: &names})
	defer fsclogging.SetHandler(nil)

	l.Info("name probe")
	if len(names) == 0 {
		t.Fatal("no record reached the handler")
	}

	return names[len(names)-1]
}
