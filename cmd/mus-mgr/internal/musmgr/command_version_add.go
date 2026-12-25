package musmgr

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	restmodel "github.com/ikafly144/au_mod_installer/v2/common/rest/model"
)

func (f *commandFactory) newVersionAddCommand() *cli.Command {
	return &cli.Command{
		Name:  "add",
		Usage: "Add a new version for a mod (external URLs are verified server-side)",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "mod-id", Usage: "Target mod ID (required)"},
			&cli.StringFlag{Name: "version-id", Usage: "Version ID (default: auto-incremented SemVer)"},
			&cli.StringSliceFlag{Name: "file", Usage: "External files to add. Format: type=...,url=...,extract_path=...,target_platform=...,sha256=... or direct HTTPS URL"},
			&cli.StringSliceFlag{Name: "dependency", Usage: "Dependencies to add. Format: mod_id:version_id:type (default: required)"},
			&cli.StringSliceFlag{Name: "feature", Usage: "Features to set. Format: name=true|false"},
			&cli.BoolFlag{Name: "set-latest", Usage: "Set this version as the latest version for the mod"},
		},
		DisableSliceFlagSeparator: true,
		ShellComplete:             f.makeShellComplete(),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			modID := cmd.String("mod-id")
			if modID == "" {
				return fmt.Errorf("mod-id required")
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			versionID := cmd.String("version-id")
			if versionID == "" {
				resp, err := client.listVersions(ctx, modID)
				if err != nil {
					return fmt.Errorf("failed to fetch existing versions for auto-increment: %w", err)
				}
				existingIDs := make([]string, len(resp.Versions))
				for i, v := range resp.Versions {
					existingIDs[i] = v.VersionID
				}
				versionID = nextVersionID(existingIDs)
				fmt.Printf("Auto-generated version ID: %s\n", versionID)
			}

			files := make([]rest.AdminModVersionFileInput, 0, len(cmd.StringSlice("file")))
			for _, fileFlag := range cmd.StringSlice("file") {
				pf := parseFileFlag(fileFlag)
				if len(pf.URLs) == 0 {
					return fmt.Errorf("invalid file specifier %q: at least one HTTPS url is required", fileFlag)
				}
				files = append(files, rest.AdminModVersionFileInput{
					Filename:       pf.Filename,
					ContentType:    restmodel.ContentType(pf.Type),
					ExtractPath:    pf.ExtractPath,
					TargetPlatform: restmodel.TargetPlatform(pf.TargetPlatform),
					ExpectedSHA256: pf.ExpectedSHA256,
					Downloads:      pf.URLs,
				})
			}

			created, err := client.createVersion(ctx, modID, rest.AdminCreateModVersionRequest{
				VersionID:    versionID,
				Files:        files,
				Dependencies: parseDependencies(cmd.StringSlice("dependency")),
				Features:     parseFeatures(cmd.StringSlice("feature")),
				SetLatest:    cmd.Bool("set-latest"),
			})
			if err != nil {
				return err
			}
			fmt.Printf("Created version: %s\n", created.VersionID)
			if cmd.Bool("set-latest") {
				fmt.Println("Set as latest version.")
			}
			return nil
		},
	}
}
