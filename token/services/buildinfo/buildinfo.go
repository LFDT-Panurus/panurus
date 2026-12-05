/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package buildinfo reports the Panurus version and the protocol versions of a binary.
package buildinfo

import (
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/LFDT-Panurus/panurus/token/core"
	fabtoken "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	zkatdlog "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

const (
	// ModulePath is the path of the Panurus root module.
	ModulePath = "github.com/LFDT-Panurus/panurus"
	// Unknown is the version reported when the binary carries no build info.
	Unknown = "unknown"
	// Devel is the version Go records for a module built from a local directory.
	Devel = "(devel)"
)

// Info is what a binary reports about Panurus. The JSON field names are a contract:
// fields are added, never renamed or removed.
type Info struct {
	// PanurusVersion is the version of the Panurus root module linked into the binary.
	// It is "(devel)" for a module replaced by a local directory.
	PanurusVersion string `json:"panurus_version"`
	// ProtocolVersion is driver.ProtocolV1, the version of the token request format.
	ProtocolVersion uint32 `json:"protocol_version"`
	// EnvelopeVersion is the session envelope version this binary sends and accepts.
	EnvelopeVersion uint32 `json:"envelope_version"`
	// Drivers are the token driver identifiers this binary supports, sorted.
	Drivers []string `json:"drivers"`
}

// Get returns the build info of the running binary.
func Get() Info {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		bi = nil
	}

	return Info{
		PanurusVersion:  moduleVersion(bi),
		ProtocolVersion: driver.ProtocolV1,
		EnvelopeVersion: jsession.CurrentVersion,
		Drivers:         Drivers(),
	}
}

// Drivers returns the sorted identifiers of the token drivers this binary supports.
func Drivers() []string {
	ids := []string{
		string(core.DriverIdentifier(fabtoken.FabTokenDriverName, fabtoken.ProtocolV1)),
		string(core.DriverIdentifier(zkatdlog.DLogNoGHDriverName, zkatdlog.ProtocolV1)),
	}
	slices.Sort(ids)

	return ids
}

// String returns the info on one line.
func (i Info) String() string {
	return fmt.Sprintf("panurus [%s] protocol [%d] envelope [%d] drivers [%s]",
		i.PanurusVersion, i.ProtocolVersion, i.EnvelopeVersion, strings.Join(i.Drivers, ","))
}

// moduleVersion returns the version of the Panurus root module in bi. A replaced dependency
// reports the replacement, because that is the code that was built. A nil bi, or a binary
// that does not link the root module, yields Unknown.
func moduleVersion(bi *debug.BuildInfo) string {
	if bi == nil {
		return Unknown
	}
	if bi.Main.Path == ModulePath {
		return versionOrDevel(bi.Main.Version)
	}
	for _, dep := range bi.Deps {
		if dep.Path != ModulePath {
			continue
		}
		if dep.Replace != nil {
			return versionOrDevel(dep.Replace.Version)
		}

		return versionOrDevel(dep.Version)
	}

	return Unknown
}

func versionOrDevel(v string) string {
	if v == "" {
		return Devel
	}

	return v
}

// Report is what the `version --json` command of a Panurus tool prints.
// The JSON field names are a contract: fields are added, never renamed or removed.
type Report struct {
	// Program is the name of the binary.
	Program string `json:"program"`
	Info
	// VCSRevision is the revision the binary was built from, empty if Go recorded none.
	VCSRevision string `json:"vcs_revision"`
	// VCSModified tells whether the tree had uncommitted changes at build time.
	VCSModified bool `json:"vcs_modified"`
	// GoVersion is the Go toolchain that built the binary.
	GoVersion string `json:"go_version"`
	// OS is the operating system the binary runs on.
	OS string `json:"os"`
	// Arch is the CPU architecture the binary runs on.
	Arch string `json:"arch"`
}

// NewReport returns the report of the running binary, named program.
func NewReport(program string) Report {
	r := Report{
		Program:   program,
		Info:      Get(),
		GoVersion: runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				r.VCSRevision = s.Value
			case "vcs.modified":
				r.VCSModified = s.Value == "true"
			}
		}
	}

	return r
}

// Write writes the report of the running binary, named program, to w: as one JSON object
// if asJSON is set, as text otherwise.
func Write(w io.Writer, program string, asJSON bool) error {
	r := NewReport(program)
	if asJSON {
		raw, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return errors.Wrap(err, "failed marshalling version report")
		}
		_, err = fmt.Fprintln(w, string(raw))

		return err
	}
	_, err := fmt.Fprintf(w, "%s:\n Panurus version: %s\n Protocol version: %d\n Envelope version: %d\n Drivers: %s\n"+
		" Revision: %s (modified: %t)\n Go version: %s\n OS/Arch: %s/%s\n",
		r.Program, r.PanurusVersion, r.ProtocolVersion, r.EnvelopeVersion, strings.Join(r.Drivers, ", "),
		r.VCSRevision, r.VCSModified, r.GoVersion, r.OS, r.Arch)

	return err
}
