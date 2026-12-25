package musmgr

import (
	"context"
	"fmt"
	"time"

	"github.com/urfave/cli/v3"
)

func (f *commandFactory) newAuditCommand() *cli.Command {
	return &cli.Command{
		Name:  "audit",
		Usage: "Inspect immutable audit logs",
		Commands: []*cli.Command{
			f.newAuditListCommand(),
		},
	}
}

func (f *commandFactory) newAuditListCommand() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "List audit log entries",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "action", Usage: "Filter by action"},
			&cli.StringFlag{Name: "target-type", Usage: "Filter by target_type"},
			&cli.StringFlag{Name: "before", Usage: "RFC3339 cursor timestamp"},
			&cli.IntFlag{Name: "limit", Usage: "Maximum entries (1..200)", Value: 50},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := requireAPI(cmd); err != nil {
				return err
			}
			client, err := f.newClient()
			if err != nil {
				return err
			}
			resp, err := client.listAuditLogs(ctx, cmd.String("action"), cmd.String("target-type"), cmd.String("before"), int(cmd.Int("limit")))
			if err != nil {
				return err
			}
			for _, e := range resp.Entries {
				actor := e.ActorType
				if e.ActorAccountID != nil {
					actor = *e.ActorAccountID
				}
				fmt.Printf("%s\t%s\t%s\t%s:%s\n", e.CreatedAt.Format(time.RFC3339), e.Action, actor, e.TargetType, e.TargetID)
			}
			return nil
		},
	}
}
