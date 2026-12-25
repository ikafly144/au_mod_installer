package musmgr

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"
)

func (f *commandFactory) newVersionListCommand() *cli.Command {
	return &cli.Command{
		Name:          "list",
		Usage:         "List versions for a mod",
		ArgsUsage:     "<mod-id>",
		ShellComplete: f.makeShellComplete(f.modIDCompleter()),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.NArg() < 1 {
				return fmt.Errorf("mod-id required")
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			resp, err := client.listVersions(ctx, cmd.Args().First())
			if err != nil {
				return err
			}
			for _, v := range resp.Versions {
				if v.Status == "yanked" {
					fmt.Printf("%s (yanked)\n", v.VersionID)
					continue
				}
				fmt.Println(v.VersionID)
			}
			return nil
		},
	}
}
