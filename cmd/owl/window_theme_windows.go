//go:build windows && !headless

package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
)

const (
	// DWMWA_COLOR_DEFAULT resets a Windows 11 DWM border/caption attribute back to OS default.
	dwmColorDefault uint32 = 0xFFFFFFFF
)

func buildInitialWindowsWindowOptions(isDark bool) application.WindowsWindow {
	theme := application.Dark
	if !isDark {
		theme = application.Light
	}

	darkBg := w32.RGB(16, 17, 20)
	darkText := w32.RGB(242, 243, 245)
	darkInactiveText := w32.RGB(161, 161, 170)
	darkBorder := w32.RGB(42, 44, 52)

	lightBg := w32.RGB(238, 239, 242)
	lightText := w32.RGB(15, 23, 42)
	lightInactiveText := w32.RGB(100, 116, 139)
	lightBorder := dwmColorDefault

	return application.WindowsWindow{
		// Explicitly pin Light/Dark instead of SystemDefault so Wails does not follow
		// Windows OS Light Mode and overwrite Owl's in-app dark theme titlebar.
		Theme: theme,
		CustomTheme: application.ThemeSettings{
			DarkModeActive: &application.WindowTheme{
				TitleBarColour:  &darkBg,
				TitleTextColour: &darkText,
				BorderColour:    &darkBorder,
			},
			DarkModeInactive: &application.WindowTheme{
				TitleBarColour:  &darkBg,
				TitleTextColour: &darkInactiveText,
				BorderColour:    &darkBorder,
			},
			LightModeActive: &application.WindowTheme{
				TitleBarColour:  &lightBg,
				TitleTextColour: &lightText,
				BorderColour:    &lightBorder,
			},
			LightModeInactive: &application.WindowTheme{
				TitleBarColour:  &lightBg,
				TitleTextColour: &lightInactiveText,
				BorderColour:    &lightBorder,
			},
		},
	}
}

func applyNativeWindowTheme(win *application.WebviewWindow, isDark bool) {
	if win == nil {
		return
	}
	application.InvokeAsync(func() {
		ptr := win.NativeWindow()
		if ptr == nil {
			return
		}
		hwnd := uintptr(ptr)
		if hwnd == 0 {
			return
		}
		if w32.IsCurrentlyHighContrastMode() || !w32.SupportsThemes() {
			return
		}

		// Apply DWMWA_USE_IMMERSIVE_DARK_MODE (controls Win10 dark titlebar & Win11 caption button polarity).
		w32.SetTheme(hwnd, isDark)
		if w32.AllowDarkModeForWindow != nil {
			w32.AllowDarkModeForWindow(w32.HWND(hwnd), isDark)
		}

		// On Windows 11 (Build 22000+), explicitly color the native titlebar, title text, and border
		// to match Owl's dark/light chrome even when Windows OS itself is set to Light Mode.
		isWin11 := w32.IsWindowsVersionAtLeast(10, 0, 22000)
		if isWin11 {
			if isDark {
				w32.SetTitleBarColour(hwnd, w32.RGB(16, 17, 20))
				w32.SetTitleTextColour(hwnd, w32.RGB(242, 243, 245))
				w32.SetBorderColour(hwnd, w32.RGB(42, 44, 52))
			} else {
				w32.SetTitleBarColour(hwnd, w32.RGB(238, 239, 242))
				w32.SetTitleTextColour(hwnd, w32.RGB(15, 23, 42))
				w32.SetBorderColour(hwnd, dwmColorDefault)
			}
		}

		// Force an immediate non-client frame repaint so the titlebar updates live without
		// needing the user to defocus and refocus the window (essential on Windows 10).
		winHWND := w32.HWND(hwnd)
		w32.SetWindowPos(
			winHWND,
			0, 0, 0, 0, 0,
			w32.SWP_NOMOVE|w32.SWP_NOSIZE|w32.SWP_NOZORDER|w32.SWP_NOACTIVATE|w32.SWP_FRAMECHANGED,
		)
		if !isWin11 {
			if w32.GetForegroundWindow() == winHWND {
				w32.SendMessage(winHWND, w32.WM_NCACTIVATE, 0, 0)
				w32.SendMessage(winHWND, w32.WM_NCACTIVATE, 1, 0)
			} else {
				w32.SendMessage(winHWND, w32.WM_NCACTIVATE, 1, 0)
				w32.SendMessage(winHWND, w32.WM_NCACTIVATE, 0, 0)
			}
		}
		w32.RedrawWindow(
			winHWND,
			nil,
			0,
			w32.RDW_FRAME|w32.RDW_INVALIDATE|w32.RDW_UPDATENOW,
		)
	})
}
