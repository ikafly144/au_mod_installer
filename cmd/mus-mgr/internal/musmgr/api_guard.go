package musmgr

import (
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"
)

func requireAPI(cmd *cli.Command) error {
	if resolveAdminAPIURL(cmd.String("api-url")) == "" {
		return fmt.Errorf("api-url required (set --api-url / MUS_API_URL, or enable loopback ADMIN_ADDR)")
	}
	if strings.TrimSpace(cmd.String("token")) == "" && strings.TrimSpace(cmd.String("token-file")) == "" {
		return fmt.Errorf("token required (set --token / MUS_API_TOKEN or --token-file / MUS_API_TOKEN_FILE)")
	}
	return nil
}
