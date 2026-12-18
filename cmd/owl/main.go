package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	owl "github.com/owl-agent/owl"
	desktop "github.com/owl-agent/owl/builtin/channel-desktop"
	"github.com/owl-agent/owl/core/kernel"
	"github.com/owl-agent/owl/core/plugin"
)

const appVersion = "0.1.0"

func main() {
	webAddr := flag.String("web", "", "Run Owl in local HTTP/SPA web mode on the given address (e.g. 127.0.0.1:18420)")
	dataDir := flag.String("data-dir", "", "Override Owl data directory (defaults to OS Application Support / XDG data dir)")
	demoInspector := flag.Bool("plugin-demo-inspector", false, "Run the built-in external JSON-RPC demo plugin subprocess worker on stdio")
	flag.Parse()

	if *demoInspector {
		os.Exit(plugin.RunDemoInspectorWorker())
	}

	appCtx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	k, err := kernel.New(appCtx, kernel.Options{
		AppCtx:          appCtx,
		DataDir:         *dataDir,
		BrandConfigJSON: owl.EmbeddedBrandConfig,
		AppVersion:      appVersion,
	})
	if err != nil {
		log.Fatalf("owl: failed to boot kernel: %v", err)
	}

	desktopAdapter := desktop.NewAdapter(nil)
	disposeDesktop, err := k.Gateway.RegisterAdapter(appCtx, desktopAdapter)
	if err != nil {
		_ = k.Close()
		log.Fatalf("owl: failed to register desktop channel adapter: %v", err)
	}
	defer func() {
		if disposeDesktop != nil {
			_ = disposeDesktop()
		}
	}()

	if *webAddr != "" {
		defer func() { _ = k.Close() }()
		if err := runWebServer(appCtx, *webAddr, k); err != nil {
			log.Fatalf("owl: web server error: %v", err)
		}
		return
	}

	if err := runDesktop(appCtx, cancel, k, desktopAdapter); err != nil {
		_ = k.Close()
		fmt.Fprintf(os.Stderr, "owl: desktop exited with error: %v\n", err)
		os.Exit(1)
	}
}
