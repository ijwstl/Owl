//go:build !darwin && !headless

package main

import "github.com/wailsapp/wails/v3/pkg/application"

func openNativeDevTools(win *application.WebviewWindow) {
	if win == nil {
		return
	}
	win.OpenDevTools()
}
