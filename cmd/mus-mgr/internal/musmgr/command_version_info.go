package musmgr

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"

	"github.com/urfave/cli/v3"
)

func (f *commandFactory) newVersionInfoCommand() *cli.Command {
	return &cli.Command{
		Name:          "info",
		Usage:         "Get details of a mod version",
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
			ver, err := client.getVersion(ctx, cmd.Args().Get(0), cmd.Args().Get(1))
			if err != nil {
				return err
			}
			b, err := json.Marshal(ver, jsontext.WithIndent("  "))
			if err != nil {
				return err
			}
			fmt.Println(string(b))
			return nil
		},
	}
}
