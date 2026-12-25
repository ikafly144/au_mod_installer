//go:build windows

package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/lang"
	"github.com/Microsoft/go-winio"
	sdk "github.com/ikafly144/discord_social_sdk"
	"github.com/nightlyone/lockfile"
	"github.com/sqweek/dialog"
	"github.com/zzl/go-win32api/v2/win32"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/platform/autostart"
	"github.com/ikafly144/au_mod_installer/v2/client/rest"
	"github.com/ikafly144/au_mod_installer/v2/client/ui"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
)

const AppUserModelID = "com.github.ikafly.au_mod_installer"

var DefaultServer = "https://modofus.sabafly.net/api/v2"
var pipeName = `\\.\pipe\au_mod_installer_ipc`

func main() {
	if hr := win32.SetCurrentProcessExplicitAppUserModelID(win32.StrToPwstr(AppUserModelID)); win32.FAILED(hr) {
		slog.Warn("SetCurrentProcessExplicitAppUserModelID returned error", "hresult", hr)
	}
	sharedURI := ""
	sharedArchive := ""
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, "mod-of-us://") {
			sharedURI = arg
			break
		}
		if strings.EqualFold(filepath.Ext(arg), ".aupack") {
			sharedArchive = arg
			break
		}
	}

	pd, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		slog.Error("Failed to get ProgramData folder path", "error", err)
		os.Exit(1)
	}
	lockPath := filepath.Join(pd, "au_mod_installer.lock")
	lock, err := lockfile.New(lockPath)
	if err != nil {
		slog.Error("Failed to create lockfile", "error", err)
		os.Exit(1)
	}
	err = lock.TryLock()
	if err != nil {
		slog.Error("Another instance is already running", "error", err)

		// Try to send URI to the existing instance via IPC
		conn, err := winio.DialPipe(pipeName, nil)
		if err == nil {
			defer conn.Close()
			if sharedURI != "" || sharedArchive != "" {
				if sharedURI != "" {
					_, _ = conn.Write([]byte("uri:" + sharedURI + "\n"))
					slog.Info("Sent shared URI to existing instance", "uri", sharedURI)
				}
				if sharedArchive != "" {
					absArchive, absErr := filepath.Abs(sharedArchive)
					if absErr == nil {
						_, _ = conn.Write([]byte("archive:" + absArchive + "\n"))
						slog.Info("Sent shared archive to existing instance", "path", absArchive)
					}
				}
			} else {
				_, _ = conn.Write([]byte("activate\n"))
				slog.Info("Sent activate command to existing instance")
			}

			_ = lock.Unlock()
			os.Exit(1)
		}

		// If pipe is not available, it means the existing instance is not available. So we can continue to run the new instance.
		slog.Warn("Failed to connect to existing instance via IPC", "error", err)
		if err := os.RemoveAll(lockPath); err != nil {
			slog.Error("Failed to remove lockfile", "error", err)
		}
		if err := lock.TryLock(); err != nil {
			slog.Error("Failed to acquire lockfile after removing it", "error", err)
			os.Exit(1)
		}
	}
	defer func() {
		if err := lock.Unlock(); err != nil {
			slog.Error("Failed to unlock lockfile", "error", err)
		}
	}()
	mainErr := realMain(sharedURI, sharedArchive)
	if mainErr != nil {
		os.Exit(1)
	}
}

func realMain(sharedURI string, sharedArchive string) error {
	var (
		localMode    string
		server       string
		silent       bool
		initial      bool
		proximitySim bool
	)

	a := app.New()
	a.Settings().SetTheme(uitheme.NewAppTheme(a.Settings().Theme()))

	social := sdk.NewClient()
	activityService := discord.NewDiscordService(social, discord.WithLocalizer(uicommon.FyneLocalizer{}))
	social.SetActivityJoinCallback(func(s string) {
		slog.Info("Received join activity callback", "uri", s)
		activityService.PushQueue(s)
	})
	social.AddLogCallback(func(arg0 string, arg1 sdk.LoggingSeverity) {
		level := slog.LevelInfo
		switch arg1 {
		case sdk.LoggingSeverityVerbose:
			level = slog.LevelDebug
		case sdk.LoggingSeverityWarning:
			level = slog.LevelWarn
		case sdk.LoggingSeverityError:
			level = slog.LevelError
		}
		slog.Default().With(slog.String("component", "discord_sdk")).Log(context.Background(), level, arg0)
	}, sdk.LoggingSeverityInfo)
	social.AddVoiceLogCallback(func(msg string, severity sdk.LoggingSeverity) {
		level := slog.LevelInfo
		levelStr := "INFO"
		switch severity {
		case sdk.LoggingSeverityVerbose:
			level = slog.LevelDebug
			levelStr = "DEBUG"
		case sdk.LoggingSeverityWarning:
			level = slog.LevelWarn
			levelStr = "WARN"
		case sdk.LoggingSeverityError:
			level = slog.LevelError
			levelStr = "ERROR"
		}
		activityService.AppendVoiceLog(levelStr, strings.TrimSpace(msg))
		slog.Default().With(slog.String("component", "discord_voice_sdk")).Log(context.Background(), level, msg)
	}, sdk.LoggingSeverityInfo)
	social.SetApplicationId(APPLICATION_ID)

	go func() {
		for {
			sdk.RunCallbacks()
			time.Sleep(20 * time.Millisecond)
		}
	}()

	flag.StringVar(&localMode, "local", "", "Path to local mods.json file for local mode")
	flag.StringVar(&server, "server", DefaultServer, "URL of the mod server")
	flag.BoolVar(&silent, "silent", false, "Start minimized in system tray")
	flag.BoolVar(&initial, "initial", false, "Indicates the application was launched from updater on startup")
	flag.BoolVar(&proximitySim, "proximity-sim", false, "Enable synthetic proximity voice simulator for testing")
	flag.Parse()

	if err := registerScheme(); err != nil {
		slog.Error("Failed to register scheme", "error", err)
	}

	autostart.SyncAutoStart(
		a.Preferences().BoolWithFallback("launch_on_startup", true),
		a.Preferences().BoolWithFallback("start_silent", true),
	)

	var client rest.Client
	if localMode != "" {
		slog.Info("Running in local mode", "path", localMode)
		f, err := rest.NewFileClient(localMode)
		if err != nil {
			slog.Error("Failed to create local file client", "error", err)
			dialog.Message(lang.LocalizeKey("error.local_client_creation_failed", "Failed to create local file client: %s"), err.Error()).Title(lang.LocalizeKey("app.error", "Error")).Error()
			return err
		}
		if err := f.LoadData(); err != nil {
			slog.Error("Failed to load data from local file", "error", err)
			dialog.Message(lang.LocalizeKey("error.local_data_load_failed", "Failed to load data from local file: %s"), err.Error()).Title(lang.LocalizeKey("app.error", "Error")).Error()
			return err
		}
		client = f
	} else {
		slog.Info("Running in server mode", "server", server)
		client = rest.NewClient(server, rest.WithAccountAuth(rest.NewDefaultCredentialStore(server), version))
	retry:
		if _, err := client.GetHealthStatus(); err != nil {
			if errors.Is(err, rest.ErrAPIVersionDeprecated) {
				slog.Warn("Server reports this API schema version is deprecated; launching update prompt", "server", server, "error", err)
				uicommon.RunDeprecatedVersionUpdateWindow(a, client, version)
				return nil
			}
			slog.Error("Failed to connect to server", "error", err)
			res, winErr := win32.MessageBox(win32.NULL, win32.StrToPwstr(lang.LocalizeKey("error.server_connection_failed", "Failed to connect to server: {{.Error}}\nCheck your connection and try again.", map[string]any{"Error": err})), win32.StrToPwstr(lang.LocalizeKey("error.connection_error", "Connection Error")), win32.MB_ICONERROR|win32.MB_RETRYCANCEL|win32.MB_SETFOREGROUND|win32.MB_TOPMOST)
			if winErr.NilOrError() != nil {
				slog.Error("Failed to show message box", "error", winErr)
			}
			if res == win32.IDRETRY {
				goto retry
			} else {
				return err
			}
		}
		go func(c rest.Client) {
			authCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if accountID, err := c.EnsureAccount(authCtx); err != nil {
				slog.Warn("Failed to ensure Mod of Us account session on startup", "error", err)
			} else if accountID != "" {
				slog.Info("Mod of Us account session ready", "account_id", accountID)
			}
		}(client)
	}

	w := a.NewWindow(lang.LocalizeKey("app.name", "Mod of Us") + " " + version)
	go func() {
		activityService.WaitReady()
		if !social.RegisterLaunchCommand(APPLICATION_ID, "") {
			slog.Warn("Failed to register launch command to Discord SDK")
		}
	}()

	activityService.SetIdleActivity(func() *sdk.Activity {
		act := sdk.NewActivity()
		act.SetType(sdk.ActivityTypesPlaying)
		act.SetName("Mod of Us")
		act.SetState(lang.LocalizeKey("discord.status.idle", "Idle"))
		act.SetDetails(lang.LocalizeKey("discord.status.idle_details", "Not currently running the game"))
		assets := sdk.NewActivityAssets()
		assets.SetLargeImage("icon")
		if version != "" {
			assets.SetLargeText(fmt.Sprintf("Mod of Us %s", version))
		} else {
			assets.SetLargeText("Mod of Us")
		}
		act.SetAssets(assets)
		return act
	}, func(d *sdk.ClientResult) {
		if !d.Successful() {
			slog.Warn("Failed to set idle activity", "error", d.ErrorCode())
		}
	})

	if err := ui.Main(w, version, sharedURI, sharedArchive,
		ui.WithSilent(silent),
		ui.WithStateOptions(
			uicommon.WithRestClient(client),
			uicommon.WithActivityService(activityService),
			uicommon.WithInitial(initial),
			uicommon.WithProximitySim(proximitySim),
		),
		ui.WithStateInit(func(s *uicommon.State) {
			go startIPCListener(s)
		}),
	); err != nil {
		slog.Error("Failed to initialize UI", "error", err)
		dialog.Message(lang.LocalizeKey("error.ui_initialization_failed", "Failed to initialize UI: %s"), err.Error()).Title(lang.LocalizeKey("app.error", "Error")).Error()
		return err
	}

	runtime.KeepAlive(social)
	return nil
}

func startIPCListener(s *uicommon.State) {
	config := &winio.PipeConfig{
		MessageMode:      true,
		InputBufferSize:  4096,
		OutputBufferSize: 4096,
	}
	ln, err := winio.ListenPipe(pipeName, config)
	if err != nil {
		slog.Error("Failed to listen on pipe", "error", err)
		return
	}

	var closeOnce sync.Once
	closePipe := func() {
		closeOnce.Do(func() {
			slog.Info("Closing IPC pipe listener")
			_ = ln.Close()
		})
	}
	s.CloseIPC = closePipe
	defer closePipe()

	for {
		conn, err := ln.Accept()
		if err != nil {
			slog.Info("IPC listener accept loop ended", "error", err)
			break
		}
		go func(c net.Conn) {
			defer c.Close()
			reader := bufio.NewReader(c)
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					if err != io.EOF && !errors.Is(err, net.ErrClosed) {
						slog.Error("Failed to read from pipe", "error", err)
					}
					break
				}
				message := strings.TrimSpace(line)
				if message == "" {
					continue
				}
				switch {
				case strings.HasPrefix(message, "uri:"):
					uri := strings.TrimPrefix(message, "uri:")
					if uri != "" && s.OnSharedURIReceived != nil {
						slog.Info("Received shared URI via IPC", "uri", uri)
						s.OnSharedURIReceived(uri)
					}
				case strings.HasPrefix(message, "archive:"):
					path := strings.TrimPrefix(message, "archive:")
					if path != "" && s.OnSharedArchiveReceived != nil {
						slog.Info("Received shared archive path via IPC", "path", path)
						s.OnSharedArchiveReceived(path)
					}
				case message == "activate":
					slog.Info("Received activate command via IPC")
					if s.OnActivateReceived != nil {
						s.OnActivateReceived()
					}
				}
			}
		}(conn)
	}
}

func registerScheme() error {
	execPath, err := os.Executable()
	if err != nil {
		return err
	}

	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\mod-of-us`, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	defer key.Close()

	if err := key.SetStringValue("", "URL:Mod of Us Protocol"); err != nil {
		return err
	}
	if err := key.SetStringValue("URL Protocol", ""); err != nil {
		return err
	}

	iconKey, _, err := registry.CreateKey(key, "DefaultIcon", registry.ALL_ACCESS)
	if err == nil {
		_ = iconKey.SetStringValue("", "\""+execPath+"\",0")
		iconKey.Close()
	}

	shellKey, _, err := registry.CreateKey(key, `shell\open\command`, registry.ALL_ACCESS)
	if err == nil {
		_ = shellKey.SetStringValue("", "\""+execPath+"\" \"%1\"")
		shellKey.Close()
	}

	extKey, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\.aupack`, registry.ALL_ACCESS)
	if err == nil {
		_ = extKey.SetStringValue("", "mod-of-us.aupack")
		extKey.Close()
	}

	fileTypeKey, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\mod-of-us.aupack`, registry.ALL_ACCESS)
	if err == nil {
		_ = fileTypeKey.SetStringValue("", "Mod of Us Archive")
		iconKey, _, iconErr := registry.CreateKey(fileTypeKey, "DefaultIcon", registry.ALL_ACCESS)
		if iconErr == nil {
			_ = iconKey.SetStringValue("", "\""+execPath+"\",0")
			iconKey.Close()
		}
		openCommandKey, _, openErr := registry.CreateKey(fileTypeKey, `shell\open\command`, registry.ALL_ACCESS)
		if openErr == nil {
			_ = openCommandKey.SetStringValue("", "\""+execPath+"\" \"%1\"")
			openCommandKey.Close()
		}
		fileTypeKey.Close()
	}

	return nil
}
