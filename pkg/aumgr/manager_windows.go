//go:build windows

package aumgr

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func getAmongUsDirFromRegistry() (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, "SOFTWARE\\Classes\\amongus\\shell\\open\\command", registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer key.Close()

	val, _, err := key.GetStringValue("")
	if err != nil {
		return "", err
	}
	if len(val) < 4 {
		return "", fmt.Errorf("unexpected registry command value: %s", val)
	}
	val = strings.Trim(strings.TrimSpace(val[:len(val)-4]), "\"")
	val, ok := strings.CutSuffix(val, "Among Us_Data\\Resources\\AmongUsHelper.exe")
	if !ok {
		return "", fmt.Errorf("among Us Helper is not supported %s", val)
	}
	val = strings.TrimSpace(val)
	if val == "" {
		return "", fmt.Errorf("unexpected empty Among Us directory in registry")
	}
	return filepath.Clean(val), nil
}

func GetAmongUsDir() (string, error) {
	if dir, err := getAmongUsDirFromRegistry(); err == nil && dir != "" {
		if hasAmongUsExecutable(dir) {
			return dir, nil
		}
	}
	installations := DetectAmongUsInstallations()
	if len(installations) > 0 {
		return installations[0].Path, nil
	}
	return "", os.ErrNotExist
}
