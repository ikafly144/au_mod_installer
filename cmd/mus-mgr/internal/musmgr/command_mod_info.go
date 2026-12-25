package musmgr

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"

	"github.com/urfave/cli/v3"
)

func (f *commandFactory) newModInfoCommand() *cli.Command {
	return &cli.Command{
		Name:          "info",
		Usage:         "Get details of a mod",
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
			mod, err := client.getMod(ctx, cmd.Args().First())
			if err != nil {
				return err
			}
			b, err := json.Marshal(mod, jsontext.WithIndent("  "))
			if err != nil {
				return err
			}
			fmt.Println(string(b))
			return nil
		},
	}
}
