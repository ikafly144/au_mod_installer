package musmgr

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"
)

func (f *commandFactory) newVersionDeleteCommand() *cli.Command {
	return &cli.Command{
		Name:          "delete",
		Usage:         "Delete a mod version",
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
			if err := client.deleteVersion(ctx, cmd.Args().Get(0), cmd.Args().Get(1)); err != nil {
				return err
			}
			fmt.Printf("Deleted version %s from mod %s\n", cmd.Args().Get(1), cmd.Args().Get(0))
			return nil
		},
	}
}
