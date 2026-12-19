//go:build windows

package aumgr

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

func LaunchAmongUs(launcherType LauncherType, amongUsDir string, dllDir string, exchangeCode string, directJoinInfo DirectJoinInfo, onStarted func(pid int) error) error {
	switch launcherType {
	case LauncherSteam:
		return launchSteam(amongUsDir, dllDir, directJoinInfo, onStarted)
	case LauncherEpicGames:
		return launchEpicGames(amongUsDir, dllDir, exchangeCode, directJoinInfo, onStarted)
	case LauncherMicrosoft:
		return launchMicrosoft(amongUsDir, dllDir, directJoinInfo, onStarted)
	default:
		return launchDefault(amongUsDir, dllDir, directJoinInfo, onStarted)
	}
}

func launchDefault(amongUsDir string, dllDir string, directJoinInfo DirectJoinInfo, onStarted func(pid int) error, args ...string) error {
	exePath := filepath.Join(amongUsDir, "Among Us.exe")
	if _, err := os.Stat(exePath); os.IsNotExist(err) {
		return fmt.Errorf("among Us executable not found: %s", exePath)
	}

	finalArgs := make([]string, 0, len(args)+8)
	finalArgs = append(finalArgs, args...)

	if dllDir != "" {
		slog.Info("Setting DLL directory", "dir", dllDir)
		if err := windows.SetDllDirectory(dllDir); err != nil {
			return fmt.Errorf("SetDllDirectory failed: %v", err)
		}

		// Add Doorstop arguments
		targetAssembly := filepath.Join(dllDir, "BepInEx", "core", "BepInEx.Unity.IL2CPP.dll")
		coreClrPath := filepath.Join(dllDir, "dotnet", "coreclr.dll")
		corlibDir := filepath.Join(dllDir, "dotnet")

		finalArgs = append(finalArgs,
			"--doorstop-enabled", "true",
			"--doorstop-target-assembly", targetAssembly,
			"--doorstop-clr-corlib-dir", corlibDir,
			"--doorstop-clr-runtime-coreclr-path", coreClrPath,
		)
	}
	if directJoinInfo.LobbyCode != "" && directJoinInfo.ServerIP != "" && directJoinInfo.ServerPort > 0 {
		finalArgs = append(finalArgs, "--lobby-code", directJoinInfo.LobbyCode)
		finalArgs = append(finalArgs, "--server-ip", directJoinInfo.ServerIP, "--server-port", strconv.FormatUint(uint64(directJoinInfo.ServerPort), 10))
	}
	if directJoinInfo.MatchMakerIp != "" {
		mmPort := directJoinInfo.MatchMakerPort
		if mmPort == 0 {
			lower := strings.ToLower(strings.TrimSpace(directJoinInfo.MatchMakerIp))
			if strings.HasPrefix(lower, "https://") {
				mmPort = 443
			} else if strings.HasPrefix(lower, "http://") {
				mmPort = 80
			}
		}
		if mmPort > 0 {
			finalArgs = append(finalArgs, "--matchmaker-ip", directJoinInfo.MatchMakerIp, "--matchmaker-port", strconv.FormatUint(uint64(mmPort), 10))
		}
	}

	cmd := exec.Command(exePath, finalArgs...)
	cmd.Dir = amongUsDir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// Redact sensitive info in logs
	logArgs := make([]string, len(finalArgs))
	copy(logArgs, finalArgs)
	for i, arg := range logArgs {
		if len(arg) > 15 && arg[:15] == "-AUTH_PASSWORD=" {
			logArgs[i] = "-AUTH_PASSWORD=*****"
		}
	}

	slog.Info("Launching Among Us", "path", exePath, "args", logArgs)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start Among Us: %w", err)
	}
	if onStarted != nil && cmd.Process != nil {
		if err := onStarted(cmd.Process.Pid); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return fmt.Errorf("launch started but failed to notify process start: %w", err)
		}
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("failed while running Among Us: %w", err)
	}

	return nil
}

func launchSteam(amongUsDir string, dllDir string, directJoinInfo DirectJoinInfo, onStarted func(pid int) error) error {
	steamRunning, err := isSteamRunning()
	if err != nil {
		return fmt.Errorf("failed to check Steam process: %w", err)
	}
	if !steamRunning {
		return fmt.Errorf("cannot launch Among Us: Steam is not running. launch Steam first")
	}

	// Directly launch the executable to support SetDllDirectory
	return launchDefault(amongUsDir, dllDir, directJoinInfo, onStarted)
}

func isSteamRunning() (bool, error) {
	processes, err := getProcesses()
	if err != nil {
		return false, err
	}
	_, foundSteam := findProcessByName(processes, "steamservice.exe")
	if !foundSteam {
		// Start steam
		cmd := exec.Command("explorer.exe", "steam://")
		if err := cmd.Start(); err != nil {
			return false, fmt.Errorf("failed to start Steam: %w", err)
		}
		timer := time.NewTimer(30 * time.Second)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer timer.Stop()
		defer ticker.Stop()
	loop:
		for {
			select {
			case <-timer.C:
				return false, nil
			case <-ticker.C:
				processes, err := getProcesses()
				if err != nil {
					slog.Error("Failed to get process list while waiting for Steam", "error", err)
					continue
				}
				if _, found := findProcessByName(processes, "steamservice.exe"); found {
					foundSteam = true
					break loop
				}
			}
			if foundSteam {
				break
			}
		}
	}
	return foundSteam, nil
}

func launchEpicGames(amongUsDir string, dllDir string, exchangeCode string, directJoinInfo DirectJoinInfo, onStarted func(pid int) error) error {
	args := []string{}
	if exchangeCode != "" {
		args = append(args, "-AUTH_PASSWORD="+exchangeCode)
		args = append(args, "-AUTH_TYPE=exchangecode")
		args = append(args, "-AUTH_LOGIN=unused")
	}
	return launchDefault(amongUsDir, dllDir, directJoinInfo, onStarted, args...)
}

func launchMicrosoft(amongUsDir string, dllDir string, directJoinInfo DirectJoinInfo, onStarted func(pid int) error) error {
	appId, err := GetXboxAppId()
	if err != nil {
		return fmt.Errorf("failed to get Xbox AppId: %w", err)
	}
	cmd := exec.Command("explorer.exe", "shell:appsFolder\\"+appId)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start Microsoft Store app: %w", err)
	}
	for range 100 {
		time.Sleep(500 * time.Millisecond)
		pList, err := getProcesses()
		if err != nil {
			slog.Error("Failed to get process list", "error", err)
			continue
		}
		p, found := findProcessByName(pList, "Among Us.exe")
		if !found {
			continue
		}

		proc, err := os.FindProcess(p.ProcessID)
		if err != nil {
			slog.Error("Failed to find Among Us process", "error", err)
			continue
		}
		slog.Info("Among Us launched successfully", "pid", p.ProcessID)
		if onStarted != nil {
			if err := onStarted(p.ProcessID); err != nil {
				_ = proc.Kill()
				return fmt.Errorf("launch started but failed to notify process start: %w", err)
			}
		}
		if _, err := proc.Wait(); err != nil {
			slog.Error("Failed to wait for Among Us process", "error", err)
		}

		return nil
	}

	return fmt.Errorf("timeout waiting for Among Us to launch")
}
