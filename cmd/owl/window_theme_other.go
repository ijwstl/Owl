//go:build !windows && !headless

package main

import "github.com/wailsapp/wails/v3/pkg/application"

func buildInitialWindowsWindowOptions(isDark bool) application.WindowsWindow {
	if isDark {
		return application.WindowsWindow{Theme: application.Dark}
	}
	return application.WindowsWindow{Theme: application.Light}
}

func applyNativeWindowTheme(_ *application.WebviewWindow, _ bool) {
	// Non-Windows platforms sync titlebar appearance via SetBackgroundColour.
}
