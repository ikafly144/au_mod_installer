package musmgr

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func (f *commandFactory) newFlagCommand() *cli.Command {
	return &cli.Command{
		Name:  "flag",
		Usage: "Manage feature flags and overrides",
		Commands: []*cli.Command{
			f.newFlagListCommand(),
			f.newFlagGetCommand(),
			f.newFlagSetCommand(),
			f.newFlagDeleteCommand(),
			f.newFlagOverrideListCommand(),
			f.newFlagOverrideAddCommand(),
			f.newFlagOverrideDelCommand(),
		},
	}
}

func (f *commandFactory) newFlagListCommand() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "List all feature flags",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			resp, err := client.listFlags(ctx)
			if err != nil {
				return err
			}
			for _, fl := range resp.Flags {
				fmt.Printf("%s\tenabled=%t\tdefault=%s\trules=%d\n", fl.Key, fl.Enabled, fl.DefaultVariant, len(fl.Rules))
			}
			return nil
		},
	}
}

func (f *commandFactory) newFlagGetCommand() *cli.Command {
	return &cli.Command{
		Name:      "get",
		Usage:     "Get a feature flag definition as JSON",
		ArgsUsage: "<flag-key>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.NArg() < 1 {
				return fmt.Errorf("flag-key required")
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			fl, err := client.getFlag(ctx, cmd.Args().First())
			if err != nil {
				return err
			}
			b, err := json.Marshal(fl, jsontext.WithIndent("  "))
			if err != nil {
				return err
			}
			fmt.Println(string(b))
			return nil
		},
	}
}

func (f *commandFactory) newFlagSetCommand() *cli.Command {
	return &cli.Command{
		Name:      "set",
		Usage:     "Upsert a feature flag definition from a JSON file",
		ArgsUsage: "<flag-key>",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "file", Usage: "Path to JSON file matching AdminUpsertFlagRequest (required)"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.NArg() < 1 {
				return fmt.Errorf("flag-key required")
			}
			path := cmd.String("file")
			if path == "" {
				return fmt.Errorf("--file required")
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var req rest.AdminUpsertFlagRequest
			if err := json.Unmarshal(raw, &req, json.RejectUnknownMembers(true)); err != nil {
				return fmt.Errorf("invalid flag JSON: %w", err)
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			saved, err := client.upsertFlag(ctx, cmd.Args().First(), req)
			if err != nil {
				return err
			}
			fmt.Printf("Saved flag %s (enabled=%t)\n", saved.Key, saved.Enabled)
			return nil
		},
	}
}

func (f *commandFactory) newFlagDeleteCommand() *cli.Command {
	return &cli.Command{
		Name:      "delete",
		Usage:     "Delete a feature flag",
		ArgsUsage: "<flag-key>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.NArg() < 1 {
				return fmt.Errorf("flag-key required")
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			if err := client.deleteFlag(ctx, cmd.Args().First()); err != nil {
				return err
			}
			fmt.Printf("Deleted flag %s\n", cmd.Args().First())
			return nil
		},
	}
}

func (f *commandFactory) newFlagOverrideListCommand() *cli.Command {
	return &cli.Command{
		Name:      "override-list",
		Usage:     "List overrides for a feature flag",
		ArgsUsage: "<flag-key>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.NArg() < 1 {
				return fmt.Errorf("flag-key required")
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			resp, err := client.listFlagOverrides(ctx, cmd.Args().First())
			if err != nil {
				return err
			}
			for _, ov := range resp.Overrides {
				exp := "-"
				if ov.ExpiresAt != nil {
					exp = ov.ExpiresAt.Format(time.RFC3339)
				}
				fmt.Printf("%s\t%s=%s\tvariant=%s\texpires=%s\t%s\n", ov.ID, ov.TargetType, ov.TargetID, ov.Variant, exp, ov.Reason)
			}
			return nil
		},
	}
}

func (f *commandFactory) newFlagOverrideAddCommand() *cli.Command {
	return &cli.Command{
		Name:      "override-add",
		Usage:     "Add or update a target override for a feature flag",
		ArgsUsage: "<flag-key>",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "target-type", Usage: "Target type", Value: "account_id"},
			&cli.StringFlag{Name: "target-id", Usage: "Target ID (required)"},
			&cli.StringFlag{Name: "variant", Usage: "Variant name (required)"},
			&cli.StringFlag{Name: "expires-at", Usage: "Optional RFC3339 expiration timestamp"},
			&cli.StringFlag{Name: "reason", Usage: "Optional reason"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.NArg() < 1 {
				return fmt.Errorf("flag-key required")
			}
			targetID := cmd.String("target-id")
			variant := cmd.String("variant")
			if targetID == "" || variant == "" {
				return fmt.Errorf("--target-id and --variant required")
			}
			var expiresAt *time.Time
			if rawExp := cmd.String("expires-at"); rawExp != "" {
				t, err := time.Parse(time.RFC3339, rawExp)
				if err != nil {
					return fmt.Errorf("invalid --expires-at: %w", err)
				}
				expiresAt = &t
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			ov, err := client.upsertFlagOverride(ctx, cmd.Args().First(), rest.AdminUpsertFlagOverrideRequest{
				TargetType: cmd.String("target-type"),
				TargetID:   targetID,
				Variant:    variant,
				ExpiresAt:  expiresAt,
				Reason:     cmd.String("reason"),
			})
			if err != nil {
				return err
			}
			fmt.Printf("Saved override %s for %s (%s=%s -> %s)\n", ov.ID, ov.FlagKey, ov.TargetType, ov.TargetID, ov.Variant)
			return nil
		},
	}
}

func (f *commandFactory) newFlagOverrideDelCommand() *cli.Command {
	return &cli.Command{
		Name:      "override-del",
		Usage:     "Delete a feature flag override",
		ArgsUsage: "<flag-key> <override-id>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.NArg() < 2 {
				return fmt.Errorf("flag-key and override-id required")
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			if err := client.deleteFlagOverride(ctx, cmd.Args().Get(0), cmd.Args().Get(1)); err != nil {
				return err
			}
			fmt.Printf("Deleted override %s from flag %s\n", cmd.Args().Get(1), cmd.Args().Get(0))
			return nil
		},
	}
}
