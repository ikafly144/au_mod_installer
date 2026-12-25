package musmgr

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func (f *commandFactory) newVersionEditCommand() *cli.Command {
	return &cli.Command{
		Name:          "edit",
		Usage:         "Edit an existing mod version",
		ArgsUsage:     "<mod-id> <version-id>",
		ShellComplete: f.makeShellComplete(f.modIDCompleter(), f.versionIDCompleter()),
		Flags: []cli.Flag{
			&cli.StringSliceFlag{Name: "dependency", Usage: "Replace dependencies. Format: mod_id:version_id:type"},
			&cli.StringSliceFlag{Name: "feature", Usage: "Replace features. Format: name=true|false"},
			&cli.BoolFlag{Name: "set-latest", Usage: "Set this version as latest on the mod"},
			&cli.BoolFlag{Name: "clear-latest-version", Usage: "Clear latest version on the mod"},
		},
		DisableSliceFlagSeparator: true,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.NArg() < 2 {
				return fmt.Errorf("mod-id and version-id required")
			}
			if cmd.Bool("set-latest") && cmd.Bool("clear-latest-version") {
				return fmt.Errorf("set-latest and clear-latest-version cannot be used together")
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			modID := cmd.Args().Get(0)
			versionID := cmd.Args().Get(1)
			req := rest.AdminUpdateModVersionRequest{
				SetLatest:          cmd.Bool("set-latest"),
				ClearLatestVersion: cmd.Bool("clear-latest-version"),
			}
			changed := req.SetLatest || req.ClearLatestVersion
			if cmd.IsSet("dependency") {
				deps := parseDependencies(cmd.StringSlice("dependency"))
				req.Dependencies = &deps
				changed = true
			}
			if cmd.IsSet("feature") {
				features := parseFeatures(cmd.StringSlice("feature"))
				req.Features = &features
				changed = true
			}
			if !changed {
				return fmt.Errorf("no update fields provided")
			}
			if _, err := client.updateVersion(ctx, modID, versionID, req); err != nil {
				return err
			}
			fmt.Printf("Updated version %s of mod %s\n", versionID, modID)
			return nil
		},
	}
}
