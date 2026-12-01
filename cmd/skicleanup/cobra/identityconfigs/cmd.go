/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package identityconfigs

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/LFDT-Panurus/panurus/cmd/skicleanup/cobra/internal/atomicfile"
	"github.com/LFDT-Panurus/panurus/cmd/skicleanup/cobra/internal/configskis"
	"github.com/LFDT-Panurus/panurus/cmd/skicleanup/cobra/signers"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/spf13/cobra"
)

// Cmd returns the Cobra Command for the identity-configs subcommand.
func Cmd() *cobra.Command {
	c := &command{}

	cmd := &cobra.Command{
		Use:   "identity-configs",
		Short: "List the SKIs of every row of the IdentityConfigurations table.",
		Long: `Reads every row of the IdentityConfigurations table, whatever its type, and
derives the SKIs of its configuration. By default it prints one line per row to
stdout: [<id>][<type>][<url>]: [<ski1>, <ski2>]. Rows without SKIs print an
empty list. A row that cannot be parsed logs a warning to stderr and the
command continues. With --skis-only it prints the sorted, de-duplicated SKIs,
one per line. Statistics go to stderr. The command is read-only.

If the table cannot be read, nothing is written to stdout or to --output.

The x509 SKI is the public-key SKI of the wallet certificate. It is not a
keystore key to delete. Idemix rows show only the user-key SKI, never nym SKIs.`,
		RunE: c.run,
	}

	flags := cmd.Flags()
	flags.StringVar(&c.configPath, "config", "", "Path to the YAML configuration file (required)")
	flags.BoolVar(&c.skisOnly, "skis-only", false, "Print only the sorted, de-duplicated SKIs, one per line")

	flags.StringVar(&c.outputPath, "output", "", "Also write the output to this file (mode 0600, replaced atomically; a symlink is replaced, not followed)")

	if err := cmd.MarkFlagRequired("config"); err != nil {
		// MarkFlagRequired only errors if the flag does not exist — this is a programming error.
		panic(err)
	}

	return cmd
}

type command struct {
	configPath string
	skisOnly   bool
	outputPath string
}

func (c *command) run(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true

	if c.outputPath == "-" {
		return errors.New("--output - is not supported: the output already goes to stdout")
	}
	if c.outputPath != "" {
		if fi, err := os.Stat(c.outputPath); err == nil && fi.IsDir() {
			return errors.Errorf("--output [%s] is a directory", c.outputPath)
		}
	}

	cfg, err := signers.LoadConfig(c.configPath)
	if err != nil {
		return errors.Wrap(err, "failed to load config")
	}

	stores, err := signers.NewStores(cfg)
	if err != nil {
		return errors.Wrap(err, "failed to open stores")
	}
	defer func() {
		if err := stores.Close(); err != nil {
			cmd.PrintErrf("warning: failed to close stores: %v\n", err)
		}
	}()

	it, err := stores.Identity.IteratorAllConfigurations(cmd.Context())
	if err != nil {
		return errors.Wrap(err, "failed to list identity configurations")
	}
	defer it.Close()

	var (
		errOut              = cmd.ErrOrStderr()
		out                 bytes.Buffer
		rows, withSKI, warn int
		all                 []string
	)
	for {
		conf, err := it.Next()
		if err != nil {
			return errors.Wrap(err, "failed to read identity configurations")
		}
		if conf == nil {
			break
		}
		rows++

		skis, err := configskis.SKIsFromConfiguration(conf.Raw)
		if err != nil {
			warn++
			skis = nil
			if _, werr := fmt.Fprintf(errOut, "WARN: identity-config [%s][%s][%s]: %v\n", conf.ID, conf.Type, conf.URL, err); werr != nil {
				return errors.Wrap(werr, "write warning")
			}
		}
		if len(skis) > 0 {
			withSKI++
		}

		if c.skisOnly {
			all = append(all, skis...)

			continue
		}
		if _, err := fmt.Fprintf(&out, "[%s][%s][%s]: [%s]\n", conf.ID, conf.Type, conf.URL, strings.Join(skis, ", ")); err != nil {
			return errors.Wrap(err, "format output")
		}
	}

	if c.skisOnly {
		slices.Sort(all)
		all = slices.Compact(all)
		for _, ski := range all {
			if _, err := fmt.Fprintln(&out, ski); err != nil {
				return errors.Wrap(err, "format output")
			}
		}
	}

	// Write stdout first: if it fails, the existing output file stays untouched.
	if _, err := cmd.OutOrStdout().Write(out.Bytes()); err != nil {
		return errors.Wrap(err, "write output to stdout")
	}
	if c.outputPath != "" {
		if err := atomicfile.Write(c.outputPath, out.Bytes()); err != nil {
			return errors.Wrapf(err, "write output to [%s]", c.outputPath)
		}
	}

	if _, err := fmt.Fprintf(errOut, "--- Statistics ---\nidentity configurations: %d\nwith SKIs: %d\nwarnings: %d\n", rows, withSKI, warn); err != nil {
		return errors.Wrap(err, "write statistics")
	}

	return nil
}
