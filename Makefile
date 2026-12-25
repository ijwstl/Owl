GO ?= go
NPM ?= npm
VERSION ?= 0.1.0
LDFLAGS := -s -w -X main.appVersion=$(VERSION)
DESKTOP_TAGS := nomsgpack$(if $(filter Darwin,$(shell uname -s)), private_mac_apis,)

.PHONY: test test-race vet frontend build-desktop build-headless build-windows-headless build-windows-desktop package-macos package-windows package-all dev-web clean

## Run all pure-Go unit & M1.5 end-to-end tests (strictly CGO_ENABLED=0)
test:
	CGO_ENABLED=0 $(GO) test -count=1 ./core/... ./pkg/... ./builtin/...

## Run race detector across concurrency-critical packages
test-race:
	$(GO) test -count=1 -race ./core/hosts/... ./core/approval/... ./core/jobs/... ./core/session/... ./core/subagent/... ./core/channel/... ./core/kernel/...

## Static analysis across all pure-Go packages
vet:
	CGO_ENABLED=0 $(GO) vet ./core/... ./pkg/... ./builtin/...

## Typecheck and build the embedded React + TypeScript + Tailwind frontend bundle
frontend:
	$(NPM) --prefix frontend run build

## Build native Wails v3 desktop binary (macOS / Linux) with embedded frontend/dist
build-desktop: frontend
	mkdir -p bin
	$(GO) build -tags "$(DESKTOP_TAGS)" -ldflags="$(LDFLAGS)" -o bin/owl ./cmd/owl

## Build 100% pure-Go (CGO_ENABLED=0) headless / local web binary
build-headless: frontend
	mkdir -p bin
	CGO_ENABLED=0 $(GO) build -tags "headless nomsgpack" -ldflags="$(LDFLAGS)" -o bin/owl-headless ./cmd/owl

## Cross-compile pure-Go Windows headless/web executable (amd64)
build-windows-headless: frontend
	mkdir -p bin
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) build -tags "headless nomsgpack" -ldflags="$(LDFLAGS)" -o bin/owl-windows-amd64-headless.exe ./cmd/owl

## Build native Windows Wails v3 desktop executable (WebView2, pure-Go on Windows / cross-compile)
build-windows-desktop: frontend
	mkdir -p bin
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) build -tags nomsgpack -ldflags="$(LDFLAGS) -H=windowsgui" -o bin/owl-windows-amd64.exe ./cmd/owl

## Package macOS Owl.app bundle & drag-to-install .dmg image into dist/
package-macos: build-desktop
	VERSION="$(VERSION)" bash packaging/macos/package_dmg.sh

## Package Windows Setup.exe (requires NSIS makensis) & portable .zip into dist/
package-windows: build-windows-desktop
	VERSION="$(VERSION)" bash packaging/windows/package_win.sh

## Package both macOS (.dmg) and Windows (Setup.exe / portable .zip) release installers
package-all: package-macos package-windows

## Launch Owl in local browser/SPA server mode on http://127.0.0.1:18420
dev-web: frontend
	CGO_ENABLED=0 $(GO) run -tags "headless nomsgpack" ./cmd/owl --web 127.0.0.1:18420

clean:
	rm -rf bin dist frontend/dist
