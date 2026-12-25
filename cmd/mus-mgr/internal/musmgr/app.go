package musmgr

import (
	"io"

	"github.com/urfave/cli/v3"
)

func NewApp() *cli.Command {
	var apiURL string
	var token string
	var tokenFile string
	var app *cli.Command

	factory := newCommandFactory(&apiURL, &token, &tokenFile, func() io.Reader {
		if app != nil && app.Reader != nil {
			return app.Reader
		}
		return nil
	})

	app = &cli.Command{
		Name:                  "mus-mgr",
		Usage:                 "Manage the au_mod_installer server via the HTTPS Admin API",
		EnableShellCompletion: true,
		Suggest:               true,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "api-url",
				Usage:       "Admin API base URL including path prefix (e.g. https://internal.example.com/api; defaults to loopback ADMIN_ADDR + PATH_PREFIX)",
				Sources:     cli.EnvVars("MUS_API_URL"),
				Destination: &apiURL,
			},
			&cli.StringFlag{
				Name:        "token",
				Usage:       "Admin Personal Access Token (mus_pat_*)",
				Sources:     cli.EnvVars("MUS_API_TOKEN"),
				Destination: &token,
			},
			&cli.StringFlag{
				Name:        "token-file",
				Usage:       "Path to a file containing the Admin PAT ('-' to read from stdin)",
				Sources:     cli.EnvVars("MUS_API_TOKEN_FILE"),
				Destination: &tokenFile,
			},
		},
		ShellComplete: factory.makeShellComplete(),
		Commands: []*cli.Command{
			factory.newModCommand(),
			factory.newVersionCommand(),
			factory.newFlagCommand(),
			factory.newAPIKeyCommand(),
			factory.newAuditCommand(),
		},
	}
	return app
}
