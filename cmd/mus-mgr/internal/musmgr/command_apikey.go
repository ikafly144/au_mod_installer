package musmgr

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func (f *commandFactory) newAPIKeyCommand() *cli.Command {
	return &cli.Command{
		Name:  "api-key",
		Usage: "Manage Admin API keys (Personal Access Tokens)",
		Commands: []*cli.Command{
			f.newAPIKeyListCommand(),
			f.newAPIKeyCreateCommand(),
			f.newAPIKeyRevokeCommand(),
		},
	}
}

func apiKeyStatus(k rest.AdminAPIKey, now time.Time) string {
	if k.RevokedAt != nil {
		return "revoked"
	}
	if k.ExpiresAt != nil && !k.ExpiresAt.After(now) {
		return "expired"
	}
	return "active"
}

func (f *commandFactory) newAPIKeyListCommand() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "List API key metadata",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			resp, err := client.listAPIKeys(ctx)
			if err != nil {
				return err
			}
			now := time.Now()
			for _, k := range resp.APIKeys {
				if _, err := fmt.Fprintf(cmd.Writer, "%s\t%s\t%s\t%s\t%s\n", k.ID, k.KeyPrefix, k.Name, apiKeyStatus(k, now), strings.Join(k.Scopes, ",")); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func (f *commandFactory) newAPIKeyCreateCommand() *cli.Command {
	return &cli.Command{
		Name:  "create",
		Usage: "Create a new scoped API key (prints plaintext token once)",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "account-id", Usage: "Owner account ID (defaults to caller account)"},
			&cli.StringFlag{Name: "name", Usage: "Human-readable key name (required)"},
			&cli.StringSliceFlag{Name: "scope", Usage: "Granted scope (repeatable, required)"},
			&cli.StringFlag{Name: "mod-id-scope", Usage: "Optional mod ID restriction"},
			&cli.StringFlag{Name: "expires-at", Usage: "Optional RFC3339 expiration timestamp"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			name := cmd.String("name")
			scopes := cmd.StringSlice("scope")
			if name == "" || len(scopes) == 0 {
				return fmt.Errorf("--name and at least one --scope required")
			}
			var modIDScope *string
			if v := cmd.String("mod-id-scope"); v != "" {
				modIDScope = &v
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
			resp, err := client.createAPIKey(ctx, rest.AdminCreateAPIKeyRequest{
				AccountID:  cmd.String("account-id"),
				Name:       name,
				Scopes:     scopes,
				ModIDScope: modIDScope,
				ExpiresAt:  expiresAt,
			})
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(cmd.Writer, "ID: %s\nPrefix: %s\nToken (shown once): %s\n", resp.APIKey.ID, resp.APIKey.KeyPrefix, resp.Token); err != nil {
				return fmt.Errorf("failed to write created API key token: %w", err)
			}
			return nil
		},
	}
}

func (f *commandFactory) newAPIKeyRevokeCommand() *cli.Command {
	return &cli.Command{
		Name:      "revoke",
		Usage:     "Revoke an API key",
		ArgsUsage: "<key-id>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			if cmd.NArg() < 1 {
				return fmt.Errorf("key-id required")
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			if err := client.revokeAPIKey(ctx, cmd.Args().First()); err != nil {
				return err
			}
			fmt.Printf("Revoked API key %s\n", cmd.Args().First())
			return nil
		},
	}
}
