package musmgr

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func (f *commandFactory) newModAddCommand() *cli.Command {
	return &cli.Command{
		Name:  "add",
		Usage: "Add a new mod",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "id", Usage: "Mod ID (default: uuid)", Value: ""},
			&cli.StringFlag{Name: "name", Usage: "Mod name (required)"},
			&cli.StringFlag{Name: "author", Usage: "Mod author (required)"},
			&cli.StringFlag{Name: "desc", Usage: "Mod description"},
			&cli.StringFlag{Name: "thumbnail-url", Usage: "Mod thumbnail URL (https)"},
			&cli.StringFlag{Name: "source-repo", Usage: "Optional source repository (e.g. owner/repo)"},
		},
		DisableSliceFlagSeparator: true,
		ShellComplete:             f.makeShellComplete(),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.String("name") == "" {
				return fmt.Errorf("name required")
			}
			if cmd.String("author") == "" {
				return fmt.Errorf("author required")
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			req := rest.AdminCreateModRequest{
				ID:          cmd.String("id"),
				Name:        cmd.String("name"),
				Author:      cmd.String("author"),
				Description: cmd.String("desc"),
			}
			if cmd.IsSet("thumbnail-url") {
				u := cmd.String("thumbnail-url")
				req.ThumbnailURI = &u
			}
			if cmd.IsSet("source-repo") {
				r := cmd.String("source-repo")
				req.SourceRepo = &r
			}
			created, err := client.createMod(ctx, req)
			if err != nil {
				return err
			}
			fmt.Printf("Created mod: %s\n", created.ID)
			return nil
		},
	}
}
