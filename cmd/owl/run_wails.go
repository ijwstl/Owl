//go:build !headless

package main

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	owl "github.com/owl-agent/owl"
	desktop "github.com/owl-agent/owl/builtin/channel-desktop"
	"github.com/owl-agent/owl/core/kernel"
	"github.com/owl-agent/owl/core/session"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func runDesktop(
	_ context.Context,
	cancel context.CancelFunc,
	k *kernel.Kernel,
	desktopAdapter *desktop.Adapter,
) error {
	cfg := k.Config.Current()
	appName := cfg.AppName
	if appName == "" {
		appName = "Owl"
	}

	svcs := k.Services()
	var quitting atomic.Bool
	var shutdownOnce sync.Once
	var unsubBus func() error

	httpMiddleware := kernel.NewHTTPMiddleware(k)
	var streamBridge *desktopStreamBridge
	if runtime.GOOS == "windows" {
		// Wails v3 on Windows WebView2 buffers AssetServer responses and omits http.Flusher.
		// Start an ephemeral loopback-only HTTP server with per-launch token authentication so
		// SSE (/api/v1/events), Quick Ask streaming, and remote host streams work natively.
		if sb, err := startDesktopStreamBridge(httpMiddleware(nil)); err == nil {
			streamBridge = sb
		}
	}

	app := application.New(application.Options{
		Name:        appName,
		Description: "Owl — Open-Source Enterprise Desktop AI Agent",
		Icon:        owl.EmbeddedAppIcon,
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		Services: []application.Service{
			application.NewService(svcs.App),
			application.NewService(svcs.Workspaces),
			application.NewService(svcs.Sessions),
			application.NewService(svcs.Approvals),
			application.NewService(svcs.Jobs),
			application.NewService(svcs.Memory),
			application.NewService(svcs.Models),
			application.NewService(svcs.Diagnostics),
			application.NewService(svcs.Plugins),
			application.NewService(svcs.Skills),
			application.NewService(svcs.MCP),
			application.NewService(svcs.Tools),
			application.NewService(svcs.Market),
			application.NewService(svcs.Retrieval),
			application.NewService(svcs.Schedules),
			application.NewService(svcs.Analytics),
			application.NewService(svcs.Channels),
			application.NewService(svcs.Runtimes),
			application.NewService(svcs.Users),
			application.NewService(svcs.LANRooms),
		},
		Assets: application.AssetOptions{
			Handler:    application.AssetFileServerFS(owl.FrontendDistFS()),
			Middleware: application.Middleware(wrapAssetMiddlewareWithStreamEnv(streamBridge, httpMiddleware)),
		},
		OnShutdown: func() {
			shutdownOnce.Do(func() {
				quitting.Store(true)
				if unsubBus != nil {
					_ = unsubBus()
				}
				if streamBridge != nil {
					_ = streamBridge.Close()
				}
				cancel()
				_ = k.Close()
			})
		},
	})

	// Bridge built-in desktop channel & SessionEventBus onto Wails v3 native events.
	desktopAdapter.SetEmitter(func(eventType string, payload any) {
		app.Event.Emit("owl:"+eventType, payload)
	})
	if k.Bus != nil {
		unsubBus = k.Bus.Subscribe("", func(evt session.BusEvent) {
			app.Event.Emit("owl:event", evt)
		})
	}

	initialDark := !strings.EqualFold(strings.TrimSpace(cfg.Runtime.UIThemeID), "builtin:light")
	initialBg := application.NewRGB(16, 17, 20)
	if !initialDark {
		initialBg = application.NewRGB(238, 239, 242)
	}
	var isDarkTheme atomic.Bool
	isDarkTheme.Store(initialDark)

	mainWin := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            appName,
		Width:            1280,
		Height:           820,
		MinWidth:         960,
		MinHeight:        640,
		BackgroundColour: initialBg,
		URL:              "/",
		EnableFileDrop:   true,
		DevToolsEnabled:  true,
		Mac: application.MacWindow{
			TitleBar:                application.MacTitleBarHiddenInset,
			InvisibleTitleBarHeight: 38,
		},
		Windows: buildInitialWindowsWindowOptions(initialDark),
	})

	// Bridge native OS drag-and-drop file paths into the frontend composer via the session event bus.
	mainWin.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		if k.Bus == nil || e == nil || e.Context() == nil {
			return
		}
		dropped := e.Context().DroppedFiles()
		if len(dropped) == 0 {
			return
		}
		go func(paths []string) {
			ctx, cancelDrop := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancelDrop()
			items := svcs.Workspaces.StageDroppedPaths(ctx, paths)
			if len(items) == 0 {
				return
			}
			k.Bus.Publish(session.BusEvent{
				Type:    session.BusEventWindowFilesDropped,
				Payload: map[string]any{"items": items},
			})
		}(append([]string(nil), dropped...))
	})

	// Sync native window chrome & background color with frontend light/dark theme
	// (macOS hidden-inset background + Windows DWM immersive dark titlebar & caption colors).
	// Keep trayWin transparent so its rounded-rectangle corners stay crisp in both themes.
	var trayWin application.Window
	k.SetWindowThemeHook(func(theme string) {
		isDark := !strings.EqualFold(strings.TrimSpace(theme), "light")
		isDarkTheme.Store(isDark)
		if !isDark {
			mainWin.SetBackgroundColour(application.NewRGB(238, 239, 242))
		} else {
			mainWin.SetBackgroundColour(application.NewRGB(16, 17, 20))
		}
		applyNativeWindowTheme(mainWin, isDark)
	})
	mainWin.OnWindowEvent(events.Common.WindowShow, func(_ *application.WindowEvent) {
		applyNativeWindowTheme(mainWin, isDarkTheme.Load())
	})

	// Native double-click titlebar zoom/maximize (non-fullscreen).
	k.SetWindowMaximizeHook(func() {
		mainWin.ToggleMaximise()
	})

	// Open WebView DevTools on demand (triggered via rapid clicks on top-left Owl brand icon).
	k.SetDevToolsHook(func() {
		openNativeDevTools(mainWin)
	})

	// Register Wails v3 native OS directory picker (Finder on macOS / GTK FileChooser on Linux).
	k.SetDirectoryPicker(func(_ context.Context, title string, multiple bool) ([]string, error) {
		if title == "" {
			title = "选择工作区目录"
		}
		dlg := app.Dialog.OpenFile().
			AttachToWindow(mainWin).
			CanChooseDirectories(true).
			CanChooseFiles(false).
			CanCreateDirectories(true).
			SetTitle(title)
		if multiple {
			paths, err := dlg.PromptForMultipleSelection()
			if err != nil {
				return nil, err
			}
			clean := make([]string, 0, len(paths))
			for _, p := range paths {
				trimmed := cleanSelectedDirPath(p)
				if trimmed != "" {
					clean = append(clean, trimmed)
				}
			}
			return clean, nil
		}
		single, err := dlg.PromptForSingleSelection()
		if err != nil {
			return nil, err
		}
		trimmed := cleanSelectedDirPath(single)
		if trimmed == "" {
			return []string{}, nil
		}
		return []string{trimmed}, nil
	})

	// Register Wails v3 native OS file picker for attaching local files in the chat composer.
	k.SetFilePicker(func(_ context.Context, title string, multiple bool) ([]string, error) {
		if title == "" {
			title = "选择文件"
		}
		dlg := app.Dialog.OpenFile().
			AttachToWindow(mainWin).
			CanChooseDirectories(false).
			CanChooseFiles(true).
			SetTitle(title)
		if multiple {
			paths, err := dlg.PromptForMultipleSelection()
			if err != nil {
				return nil, err
			}
			clean := make([]string, 0, len(paths))
			for _, p := range paths {
				if trimmed := strings.TrimSpace(p); trimmed != "" {
					clean = append(clean, trimmed)
				}
			}
			return clean, nil
		}
		single, err := dlg.PromptForSingleSelection()
		if err != nil {
			return nil, err
		}
		if trimmed := strings.TrimSpace(single); trimmed != "" {
			return []string{trimmed}, nil
		}
		return []string{}, nil
	})

	// Register Wails v3 native OS save-file dialog (macOS NSSavePanel / Windows IFileSaveDialog / Linux GTK).
	k.SetSaveFilePicker(func(_ context.Context, title, defaultFilename string) (string, error) {
		if strings.TrimSpace(title) == "" {
			title = "导出文件"
		}
		dlg := app.Dialog.SaveFile().
			AttachToWindow(mainWin).
			SetMessage(title).
			CanCreateDirectories(true)
		if fn := strings.TrimSpace(defaultFilename); fn != "" {
			dlg.SetFilename(fn)
		}
		selected, err := dlg.PromptForSingleSelection()
		if err != nil {
			// Wails returns an error or empty path when the user cancels the dialog;
			// treat cancellation as empty string + nil error.
			lower := strings.ToLower(err.Error())
			if strings.Contains(lower, "cancel") {
				return "", nil
			}
			return "", err
		}
		return strings.TrimSpace(selected), nil
	})

	// Hide window to system tray instead of exiting when user closes the window,
	// preserving active background jobs and IM long-lived connections.
	mainWin.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if quitting.Load() {
			return
		}
		e.Cancel()
		mainWin.Hide()
	})

	// Configure cross-platform Wails v3 system tray with a custom Lemon-style popover panel:
	// - macOS uses a pure monochrome template icon (auto white/black on menu bar) with no text label.
	// - Both left-click and right-click toggle the frameless popover card anchored beneath the icon.
	tray := app.SystemTray.New()
	if runtime.GOOS == "darwin" {
		if len(owl.EmbeddedTrayIcon) > 0 {
			tray.SetTemplateIcon(owl.EmbeddedTrayIcon)
		}
	} else if len(owl.EmbeddedAppIcon) > 0 {
		tray.SetIcon(owl.EmbeddedAppIcon)
	}
	tray.SetTooltip(appName + " — Desktop AI Agent")

	trayWin = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "tray",
		Title:            appName,
		Width:            340,
		Height:           472,
		Frameless:        true,
		AlwaysOnTop:      true,
		Hidden:           true,
		DisableResize:    true,
		HideOnEscape:     true,
		HideOnFocusLost:  true,
		URL:              "/?view=tray",
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Mac: application.MacWindow{
			WindowClass:  application.MacWindowClassPanel,
			Backdrop:     application.MacBackdropTransparent,
			CornerRadius: 14,
		},
		Windows: application.WindowsWindow{
			HiddenOnTaskbar: true,
		},
	})

	trayWin.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if quitting.Load() {
			return
		}
		e.Cancel()
		trayWin.Hide()
	})

	var lastTrayBlurUnixMs atomic.Int64
	trayWin.OnWindowEvent(events.Common.WindowLostFocus, func(_ *application.WindowEvent) {
		lastTrayBlurUnixMs.Store(time.Now().UnixMilli())
	})

	k.SetTrayActionHook(func(action, target string) {
		trayWin.Hide()
		if action == "quit" {
			quitting.Store(true)
			app.Quit()
			return
		}
		mainWin.Show()
		mainWin.Focus()
		if k.Bus != nil && (action == "navigate" || action == "new_chat" || action == "open_session") {
			k.Bus.Publish(session.BusEvent{
				Type: session.BusEventAppNavigate,
				Payload: map[string]string{
					"action": action,
					"target": target,
				},
			})
		}
	})

	tray.AttachWindow(trayWin).WindowOffset(0)
	toggleTrayPopover := func() {
		if trayWin.IsVisible() {
			trayWin.Hide()
			return
		}
		// Prevent hide-on-blur followed immediately by re-show when clicking the tray icon to dismiss.
		if time.Now().UnixMilli()-lastTrayBlurUnixMs.Load() < 240 {
			return
		}
		if runtime.GOOS == "darwin" {
			// Position before and after Show() so even on first initialization (when Wails lazily
			// creates the native NSWindow), the panel snaps flush right beneath the macOS menu bar
			// with zero unintended gap.
			_ = tray.PositionWindow(trayWin, 0)
			trayWin.Show().Focus()
			_ = tray.PositionWindow(trayWin, 0)
			return
		}
		tray.ShowWindow()
	}
	tray.OnClick(toggleTrayPopover)
	tray.OnRightClick(toggleTrayPopover)

	// On macOS, Wails v3's default ApplicationShouldHandleReopen listener calls Show() on
	// every hidden window in app.Window.GetAll(), which inadvertently pops up the hidden
	// menu-bar trayWin in the center on top of mainWin when clicking the Dock icon.
	// Intercept Reopen via an application event hook, cancel the default broadcast, and
	// restore only mainWin cleanly.
	if runtime.GOOS == "darwin" {
		app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(e *application.ApplicationEvent) {
			e.Cancel()
			if trayWin != nil && trayWin.IsVisible() {
				trayWin.Hide()
			}
			mainWin.Show()
			mainWin.Focus()
		})
	}

	return app.Run()
}

func cleanSelectedDirPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "/" {
		return trimmed
	}
	// Preserve Windows drive roots like "C:\"
	if len(trimmed) == 3 && trimmed[1] == ':' && (trimmed[2] == '\\' || trimmed[2] == '/') {
		return trimmed
	}
	return strings.TrimRight(trimmed, "/\\")
}
