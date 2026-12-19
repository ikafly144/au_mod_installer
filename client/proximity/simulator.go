package proximity

import (
	"context"
	"sync"
	"time"
)

// Simulator generates synthetic Among Us GameSnapshots at 20Hz for unit tests and -proximity-sim mode.
type Simulator struct {
	mu       sync.Mutex
	snapshot GameSnapshot
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// NewSimulator initializes a simulator with a local player and one simulated remote player.
func NewSimulator(lobbyCode string) *Simulator {
	if lobbyCode == "" {
		lobbyCode = "SIMVC1"
	}
	return &Simulator{
		snapshot: GameSnapshot{
			Version:        2,
			Connected:      true,
			LobbyCode:      lobbyCode,
			ServerIP:       "127.0.0.1",
			ServerPort:     22023,
			MatchMakerIP:   "sim.modofus.local",
			MatchMakerPort: 443,
			GameState:      "Started",
			Phase:          PhaseTasks,
			MapID:          0,
			HostClientID:   1,
			LocalClientID:  1,
			LocalPlayerID:  0,
			ActiveCameras:  []Vec2{{X: 10, Y: 0}},
			Players: []PlayerState{
				{
					ClientID: 1,
					PlayerID: 0,
					Name:     "LocalPlayer",
					ColorID:  0,
					X:        0,
					Y:        0,
					IsLocal:  true,
				},
				{
					ClientID: 2,
					PlayerID: 1,
					Name:     "SimMate",
					ColorID:  1,
					X:        1.5,
					Y:        0,
				},
			},
		},
	}
}

// Start begins feeding snapshots to ctrl at 20Hz until Stop or ctx cancellation.
func (s *Simulator) Start(ctx context.Context, ctrl *Controller) {
	runCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()

	ctrl.OnIPCConnectionChanged(true)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				snap := s.Snapshot()
				ctrl.OnGameSnapshot(&snap)
			}
		}
	}()
}

// Stop stops the simulator goroutine.
func (s *Simulator) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

// Snapshot returns a copy of the current simulated GameSnapshot.
func (s *Simulator) Snapshot() GameSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.snapshot
	cp.TimestampMs = time.Now().UnixMilli()
	cp.Players = append([]PlayerState(nil), s.snapshot.Players...)
	cp.ActiveCameras = append([]Vec2(nil), s.snapshot.ActiveCameras...)
	return cp
}

// SetLobbyCode updates the simulated room code.
func (s *Simulator) SetLobbyCode(code string) {
	s.mu.Lock()
	s.snapshot.LobbyCode = code
	s.mu.Unlock()
}

// SetPhase updates the simulated game phase.
func (s *Simulator) SetPhase(phase GamePhase) {
	s.mu.Lock()
	s.snapshot.Phase = phase
	if phase == PhaseLobby {
		s.snapshot.GameState = "Joined"
	} else {
		s.snapshot.GameState = "Started"
	}
	s.mu.Unlock()
}

// SetRemoteDistance moves the simulated remote player along the X axis relative to local player.
func (s *Simulator) SetRemoteDistance(xOffset float32) {
	s.mu.Lock()
	if len(s.snapshot.Players) > 1 {
		s.snapshot.Players[1].X = s.snapshot.Players[0].X + xOffset
		s.snapshot.Players[1].Y = s.snapshot.Players[0].Y
	}
	s.mu.Unlock()
}

// SetRemoteFlags sets simulated flags on the remote player.
func (s *Simulator) SetRemoteFlags(dead, inVent, occluded bool) {
	s.mu.Lock()
	if len(s.snapshot.Players) > 1 {
		s.snapshot.Players[1].IsDead = dead
		s.snapshot.Players[1].InVent = inVent
		s.snapshot.Players[1].Occluded = occluded
		if occluded {
			s.snapshot.Players[1].OcclusionFactor = 1.0
		} else {
			s.snapshot.Players[1].OcclusionFactor = 0
		}
	}
	s.mu.Unlock()
}

// SetLocalFlags sets simulated flags on the local player and match conditions.
func (s *Simulator) SetLocalFlags(dead, inVent, commsSabotaged, watchingCams bool) {
	s.mu.Lock()
	if len(s.snapshot.Players) > 0 {
		s.snapshot.Players[0].IsDead = dead
		s.snapshot.Players[0].InVent = inVent
	}
	s.snapshot.CommsSabotaged = commsSabotaged
	s.snapshot.IsWatchingCameras = watchingCams
	s.mu.Unlock()
}
