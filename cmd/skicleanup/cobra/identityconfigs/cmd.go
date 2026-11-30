/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package identityconfigs

import (
	"fmt"
	"slices"
	"strings"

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

The x509 SKI is the public-key SKI of the wallet certificate. It is not a
keystore key to delete. Idemix rows show only the user-key SKI, never nym SKIs.`,
		RunE: c.run,
	}

	flags := cmd.Flags()
	flags.StringVar(&c.configPath, "config", "", "Path to the YAML configuration file (required)")
	flags.BoolVar(&c.skisOnly, "skis-only", false, "Print only the sorted, de-duplicated SKIs, one per line")

	if err := cmd.MarkFlagRequired("config"); err != nil {
		// MarkFlagRequired only errors if the flag does not exist — this is a programming error.
		panic(err)
	}

	return cmd
}

type command struct {
	configPath string
	skisOnly   bool
}

func (c *command) run(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true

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
		out, errOut         = cmd.OutOrStdout(), cmd.ErrOrStderr()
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
		if _, err := fmt.Fprintf(out, "[%s][%s][%s]: [%s]\n", conf.ID, conf.Type, conf.URL, strings.Join(skis, ", ")); err != nil {
			return errors.Wrap(err, "write to stdout")
		}
	}

	if c.skisOnly {
		slices.Sort(all)
		all = slices.Compact(all)
		for _, ski := range all {
			if _, err := fmt.Fprintln(out, ski); err != nil {
				return errors.Wrap(err, "write to stdout")
			}
		}
	}

	if _, err := fmt.Fprintf(errOut, "--- Statistics ---\nidentity configurations: %d\nwith SKIs: %d\nwarnings: %d\n", rows, withSKI, warn); err != nil {
		return errors.Wrap(err, "write statistics")
	}

	return nil
}
