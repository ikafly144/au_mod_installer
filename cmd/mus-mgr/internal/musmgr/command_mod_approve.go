package musmgr

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func (f *commandFactory) newModApproveCommand() *cli.Command {
	return &cli.Command{
		Name:          "approve",
		Usage:         "Approve a mod for public listing and OIDC publishing",
		ArgsUsage:     "<mod-id>",
		ShellComplete: f.makeShellComplete(f.modIDCompleter()),
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:  "source-repo",
				Usage: "Optional GitHub repository (owner/repo) to bind for OIDC publishing",
			},
			&cli.StringFlag{
				Name:  "ref-pattern",
				Usage: "Optional allowed OIDC ref pattern (defaults to refs/tags/*)",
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
			var req rest.AdminApproveModRequest
			if cmd.IsSet("source-repo") {
				v := cmd.String("source-repo")
				req.SourceRepo = &v
			}
			if cmd.IsSet("ref-pattern") {
				v := cmd.String("ref-pattern")
				req.AllowedOIDCRefPattern = &v
			}
			mod, err := client.approveMod(ctx, cmd.Args().First(), req)
			if err != nil {
				return err
			}
			fmt.Printf("Approved mod %s (status=%s)\n", mod.ID, mod.Status)
			return nil
		},
	}
}
