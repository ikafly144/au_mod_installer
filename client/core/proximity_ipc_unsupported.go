//go:build !windows

package core

import (
	"context"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
)

func (a *App) StartProximityIPC(ctx context.Context, pid int, onSnapshot func(*proximity.GameSnapshot), onConnected func(bool)) {
}
