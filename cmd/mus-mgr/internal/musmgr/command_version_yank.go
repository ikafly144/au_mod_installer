package musmgr

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"
)

func (f *commandFactory) newVersionYankCommand() *cli.Command {
	return &cli.Command{
		Name:          "yank",
		Usage:         "Yank a mod version (exclude from public catalog and recompute latest)",
		ArgsUsage:     "<mod-id> <version-id>",
		ShellComplete: f.makeShellComplete(f.modIDCompleter(), f.versionIDCompleter()),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.NArg() < 2 {
				return fmt.Errorf("mod-id and version-id required")
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			ver, err := client.yankVersion(ctx, cmd.Args().Get(0), cmd.Args().Get(1))
			if err != nil {
				return err
			}
			fmt.Printf("Yanked version %s of mod %s\n", ver.VersionID, ver.ModID)
			return nil
		},
	}
}
