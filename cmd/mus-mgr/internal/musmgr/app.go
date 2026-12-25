package musmgr

import "github.com/urfave/cli/v3"

func NewApp() *cli.Command {
	var apiURL string
	var token string
	factory := newCommandFactory(&apiURL, &token)

	return &cli.Command{
		Name:                  "mus-mgr",
		Usage:                 "Manage the au_mod_installer server via the HTTPS Admin API",
		EnableShellCompletion: true,
		Suggest:               true,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "api-url",
				Usage:       "Admin API base URL including path prefix (e.g. https://internal.example.com/api)",
				Sources:     cli.EnvVars("MUS_API_URL"),
				Destination: &apiURL,
			},
			&cli.StringFlag{
				Name:        "token",
				Usage:       "Admin Personal Access Token (mus_pat_*)",
				Sources:     cli.EnvVars("MUS_API_TOKEN"),
				Destination: &token,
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
}
