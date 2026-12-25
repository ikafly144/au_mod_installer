package musmgr

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func (f *commandFactory) newModEditCommand() *cli.Command {
	return &cli.Command{
		Name:          "edit",
		Usage:         "Edit an existing mod",
		ArgsUsage:     "<mod-id>",
		ShellComplete: f.makeShellComplete(f.modIDCompleter()),
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "name", Usage: "Updated mod name"},
			&cli.StringFlag{Name: "author", Usage: "Updated mod author"},
			&cli.StringFlag{Name: "desc", Usage: "Updated mod description"},
			&cli.StringFlag{Name: "thumbnail-url", Usage: "Updated mod thumbnail URL"},
			&cli.BoolFlag{Name: "clear-thumbnail", Usage: "Clear thumbnail URL"},
			&cli.StringFlag{Name: "source-repo", Usage: "Updated source repository"},
			&cli.BoolFlag{Name: "clear-source-repo", Usage: "Clear source repository"},
			&cli.StringFlag{Name: "latest-version-id", Usage: "Updated latest version ID"},
			&cli.BoolFlag{Name: "clear-latest-version", Usage: "Clear latest version ID"},
		},
		DisableSliceFlagSeparator: true,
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
			modID := cmd.Args().First()
			req := rest.AdminUpdateModRequest{
				ClearThumbnail:     cmd.Bool("clear-thumbnail"),
				ClearSourceRepo:    cmd.Bool("clear-source-repo"),
				ClearLatestVersion: cmd.Bool("clear-latest-version"),
			}
			hasUpdate := req.ClearThumbnail || req.ClearSourceRepo || req.ClearLatestVersion
			if cmd.IsSet("name") {
				v := cmd.String("name")
				req.Name = &v
				hasUpdate = true
			}
			if cmd.IsSet("author") {
				v := cmd.String("author")
				req.Author = &v
				hasUpdate = true
			}
			if cmd.IsSet("desc") {
				v := cmd.String("desc")
				req.Description = &v
				hasUpdate = true
			}
			if !req.ClearThumbnail && cmd.IsSet("thumbnail-url") {
				v := cmd.String("thumbnail-url")
				req.ThumbnailURI = &v
				hasUpdate = true
			}
			if !req.ClearSourceRepo && cmd.IsSet("source-repo") {
				v := cmd.String("source-repo")
				req.SourceRepo = &v
				hasUpdate = true
			}
			if !req.ClearLatestVersion && cmd.IsSet("latest-version-id") {
				v := cmd.String("latest-version-id")
				req.LatestVersionID = &v
				hasUpdate = true
			}
			if !hasUpdate {
				return fmt.Errorf("no update fields provided")
			}
			if _, err := client.updateMod(ctx, modID, req); err != nil {
				return err
			}
			fmt.Println("Updated mod:", modID)
			return nil
		},
	}
}
