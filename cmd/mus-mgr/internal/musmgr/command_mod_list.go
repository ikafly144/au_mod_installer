package musmgr

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"
)

func (f *commandFactory) newModListCommand() *cli.Command {
	return &cli.Command{
		Name:          "list",
		Usage:         "List mods",
		ShellComplete: f.makeShellComplete(),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			resp, err := client.listMods(ctx, "", 100)
			if err != nil {
				return err
			}
			for _, mod := range resp.Mods {
				fmt.Printf("%s\t%s\t%s\n", mod.ID, mod.Name, mod.Author)
			}
			return nil
		},
	}
}
