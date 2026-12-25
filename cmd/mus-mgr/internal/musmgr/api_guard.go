package musmgr

import (
	"fmt"

	"github.com/urfave/cli/v3"
)

func requireAPI(cmd *cli.Command) error {
	if cmd.String("api-url") == "" {
		return fmt.Errorf("api-url required (set --api-url or MUS_API_URL)")
	}
	if cmd.String("token") == "" {
		return fmt.Errorf("token required (set --token or MUS_API_TOKEN)")
	}
	return nil
}
