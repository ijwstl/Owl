package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	owl "github.com/owl-agent/owl"
	desktop "github.com/owl-agent/owl/builtin/channel-desktop"
	"github.com/owl-agent/owl/core/kernel"
)

// appVersion can be overridden at link time via -ldflags "-X main.appVersion=1.0.0".
var appVersion = "0.1.0"

// ensureDarwinAppPATH enriches PATH when launched as a Finder/Spotlight .app bundle on macOS,
// where launchd provides only /usr/bin:/bin:/usr/sbin:/sbin and omits Homebrew/user toolchains.
func ensureDarwinAppPATH() {
	if runtime.GOOS != "darwin" {
		return
	}
	cur := os.Getenv("PATH")
	existing := make(map[string]struct{})
	for _, p := range filepath.SplitList(cur) {
		if p != "" {
			existing[p] = struct{}{}
		}
	}
	candidates := []string{
		"/opt/homebrew/bin",
		"/opt/homebrew/sbin",
		"/usr/local/bin",
		"/usr/local/sbin",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".local", "share", "fnm", "aliases", "default", "bin"),
			filepath.Join(home, "Library", "Application Support", "fnm", "aliases", "default", "bin"),
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, ".nvm", "current", "bin"),
			filepath.Join(home, ".npm-global", "bin"),
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, ".cargo", "bin"),
		)
	}
	added := make([]string, 0, len(candidates))
	for _, dir := range candidates {
		if _, ok := existing[dir]; ok {
			continue
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			added = append(added, dir)
		}
	}
	if len(added) == 0 {
		return
	}
	if cur != "" {
		_ = os.Setenv("PATH", cur+string(os.PathListSeparator)+strings.Join(added, string(os.PathListSeparator)))
	} else {
		_ = os.Setenv("PATH", strings.Join(added, string(os.PathListSeparator)))
	}
}

func main() {
	ensureDarwinAppPATH()
	webAddr := flag.String("web", "", "Run Owl in local HTTP/SPA web mode on the given address (e.g. 127.0.0.1:18420)")
	dataDir := flag.String("data-dir", "", "Override Owl data directory (defaults to OS Application Support / XDG data dir)")
	remoteEnable := flag.Bool("remote-enable", false, "Enable LAN remote control server on startup (allows paired Owl controllers on the LAN)")
	remotePort := flag.Int("remote-port", 0, "Override LAN remote control server port (default 18422)")
	flag.Parse()

	appCtx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	k, err := kernel.New(appCtx, kernel.Options{
		AppCtx:          appCtx,
		DataDir:         *dataDir,
		BrandConfigJSON: owl.EmbeddedBrandConfig,
		AppVersion:      appVersion,
		RemoteEnable:    *remoteEnable,
		RemotePort:      *remotePort,
	})
	if err != nil {
		log.Fatalf("owl: failed to boot kernel: %v", err)
	}
	if *remoteEnable && k.Hosts != nil {
		st := k.Hosts.LocalServerStatus()
		if st.Running {
			fmt.Printf("LAN remote control active on port %d (%s)\n", st.Port, st.PrimaryURL)
			if st.PairingURI != "" {
				fmt.Printf("Pairing URI: %s\n", st.PairingURI)
			}
		} else if st.Error != "" {
			fmt.Fprintf(os.Stderr, "owl: warning: LAN remote control failed to start: %s\n", st.Error)
		}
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
