//go:build !headless

package main

import (
	"context"
	"fmt"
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
		},
		Assets: application.AssetOptions{
			Handler:    application.AssetFileServerFS(owl.FrontendDistFS()),
			Middleware: application.Middleware(kernel.NewHTTPMiddleware(k)),
		},
		OnShutdown: func() {
			shutdownOnce.Do(func() {
				quitting.Store(true)
				if unsubBus != nil {
					_ = unsubBus()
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

	mainWin := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            appName,
		Width:            1280,
		Height:           820,
		MinWidth:         960,
		MinHeight:        640,
		BackgroundColour: application.NewRGB(16, 17, 20),
		URL:              "/",
		EnableFileDrop:   true,
		Mac: application.MacWindow{
			TitleBar:                application.MacTitleBarHiddenInset,
			InvisibleTitleBarHeight: 38,
		},
		Windows: application.WindowsWindow{
			Theme: application.SystemDefault,
		},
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

	// Sync native window background color with frontend light/dark theme so the macOS titlebar matches seamlessly.
	k.SetWindowThemeHook(func(theme string) {
		if strings.EqualFold(theme, "light") {
			mainWin.SetBackgroundColour(application.NewRGB(246, 246, 247))
		} else {
			mainWin.SetBackgroundColour(application.NewRGB(16, 17, 20))
		}
	})

	// Native double-click titlebar zoom/maximize (non-fullscreen).
	k.SetWindowMaximizeHook(func() {
		mainWin.ToggleMaximise()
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

	// Configure cross-platform Wails v3 system tray:
	// - macOS uses a pure monochrome template icon (automatically white on dark menu bar / black on light)
	//   with NO text label beside it, matching native macOS menu bar conventions.
	// - Clicking the icon opens a live-updating status & quick-action menu (today/total tokens, sessions, schedules).
	tray := app.SystemTray.New()
	if runtime.GOOS == "darwin" {
		if len(owl.EmbeddedTrayIcon) > 0 {
			tray.SetTemplateIcon(owl.EmbeddedTrayIcon)
		}
	} else if len(owl.EmbeddedAppIcon) > 0 {
		tray.SetIcon(owl.EmbeddedAppIcon)
	}
	tray.SetTooltip(appName + " — Desktop AI Agent")

	trayMenu := application.NewMenu()
	tokenStatItem := trayMenu.Add("今日 Token: —  ·  累计: —").SetEnabled(false)
	sessionStatItem := trayMenu.Add("会话: —  ·  运行中 0").SetEnabled(false)
	scheduleStatItem := trayMenu.Add("定时任务: 0 个已启用").SetEnabled(false)
	trayMenu.AddSeparator()

	showAndNavigate := func(target string) {
		mainWin.Show()
		mainWin.Focus()
		if target != "" {
			app.Event.Emit("owl:navigate", target)
		}
	}

	trayMenu.Add("打开 " + appName).OnClick(func(_ *application.Context) {
		showAndNavigate("")
	})
	trayMenu.Add("新建对话").OnClick(func(_ *application.Context) {
		showAndNavigate("new_chat")
	})
	trayMenu.Add("定时任务").OnClick(func(_ *application.Context) {
		showAndNavigate("schedules")
	})
	trayMenu.Add("用量统计").OnClick(func(_ *application.Context) {
		showAndNavigate("analytics")
	})
	trayMenu.AddSeparator()
	trayMenu.Add("退出 " + appName).OnClick(func(_ *application.Context) {
		quitting.Store(true)
		app.Quit()
	})
	tray.SetMenu(trayMenu)

	var appReady atomic.Bool
	var trayRefreshMu sync.Mutex
	var lastTrayRefresh time.Time
	refreshTrayStats := func(force bool) {
		if !appReady.Load() || quitting.Load() {
			return
		}
		trayRefreshMu.Lock()
		if !force && time.Since(lastTrayRefresh) < 1200*time.Millisecond {
			trayRefreshMu.Unlock()
			return
		}
		lastTrayRefresh = time.Now()
		trayRefreshMu.Unlock()

		ctx, cancelSnap := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancelSnap()
		snap, err := svcs.Analytics.GetTraySnapshot(ctx)
		if err != nil || snap == nil {
			return
		}
		tokenStatItem.SetLabel(fmt.Sprintf("今日 Token: %s  ·  累计: %s", formatCompactTokens(snap.TodayTokens), formatCompactTokens(snap.TotalTokens)))
		sessLine := fmt.Sprintf("会话: %d  ·  运行中 %d", snap.TotalSessions, snap.RunningSessions)
		if snap.PendingApprovals > 0 {
			sessLine += fmt.Sprintf("  ·  待审批 %d", snap.PendingApprovals)
		}
		sessionStatItem.SetLabel(sessLine)
		scheduleStatItem.SetLabel(fmt.Sprintf("定时任务: %d 个已启用", snap.EnabledSchedules))
		trayMenu.Update()
	}

	// Populate live stats as soon as the native event loop is ready and whenever key events arrive.
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(_ *application.ApplicationEvent) {
		appReady.Store(true)
		go refreshTrayStats(true)
	})
	if k.Bus != nil {
		unsubTray := k.Bus.Subscribe("", func(evt session.BusEvent) {
			switch evt.Type {
			case session.BusEventEventAppended,
				session.BusEventStatusChanged,
				session.BusEventApprovalUpdated,
				session.BusEventSessionUpdated,
				"schedule.updated":
				go refreshTrayStats(false)
			}
		})
		prevUnsub := unsubBus
		unsubBus = func() error {
			_ = unsubTray()
			if prevUnsub != nil {
				return prevUnsub()
			}
			return nil
		}
	}

	openFreshTrayMenu := func() {
		refreshTrayStats(true)
		tray.OpenMenu()
	}
	tray.OnClick(openFreshTrayMenu)
	tray.OnRightClick(openFreshTrayMenu)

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

func formatCompactTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
