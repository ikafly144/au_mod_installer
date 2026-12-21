//go:build windows

package core

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
)

// StartProximityIPC connects to LobbyUtilsProximityPipe-<pid> and streams 20Hz GameSnapshots
// until ctx is cancelled. Missing/older plugins are tolerated gracefully with backoff retries.
func (a *App) StartProximityIPC(ctx context.Context, pid int, onSnapshot func(*proximity.GameSnapshot), onConnected func(bool)) {
	if pid <= 0 {
		return
	}
	pipeName := fmt.Sprintf(`\\.\pipe\LobbyUtilsProximityPipe-%d`, pid)

	go func() {
		backoff := 500 * time.Millisecond
		const maxBackoff = 3 * time.Second

		for {
			if ctx.Err() != nil {
				if onConnected != nil {
					onConnected(false)
				}
				return
			}

			dialCtx, cancelDial := context.WithTimeout(ctx, 2*time.Second)
			conn, err := winio.DialPipeContext(dialCtx, pipeName)
			cancelDial()
			if err != nil {
				if onConnected != nil {
					onConnected(false)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(backoff):
				}
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}

			backoff = 500 * time.Millisecond
			slog.Info("Connected to LobbyUtils Proximity IPC", "pid", pid)
			if onConnected != nil {
				onConnected(true)
			}

			readProximityStream(ctx, conn, onSnapshot)
			_ = conn.Close()

			if onConnected != nil {
				onConnected(false)
			}
			if ctx.Err() != nil {
				return
			}
		}
	}()
}

func readProximityStream(ctx context.Context, conn net.Conn, onSnapshot func(*proximity.GameSnapshot)) {
	doneWatch := make(chan struct{})
	defer close(doneWatch)

	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-doneWatch:
		}
	}()

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var snap proximity.GameSnapshot
		if err := json.Unmarshal([]byte(line), &snap); err != nil {
			slog.Debug("Failed to decode proximity IPC snapshot", "error", err)
			continue
		}
		if onSnapshot != nil {
			onSnapshot(&snap)
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		slog.Debug("Proximity IPC stream ended", "error", err)
	}
}
