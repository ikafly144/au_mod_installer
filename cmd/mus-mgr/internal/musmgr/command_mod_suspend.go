package musmgr

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func (f *commandFactory) newModSuspendCommand() *cli.Command {
	return &cli.Command{
		Name:          "suspend",
		Usage:         "Suspend a mod (hide from public catalog and block OIDC publishing)",
		ArgsUsage:     "<mod-id>",
		ShellComplete: f.makeShellComplete(f.modIDCompleter()),
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:  "reason",
				Usage: "Optional reason for suspending the mod",
			},
		},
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
			mod, err := client.suspendMod(ctx, cmd.Args().First(), rest.AdminSuspendModRequest{
				Reason: cmd.String("reason"),
			})
			if err != nil {
				return err
			}
			fmt.Printf("Suspended mod %s (status=%s)\n", mod.ID, mod.Status)
			return nil
		},
	}
}
