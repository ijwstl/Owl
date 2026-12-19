GO ?= go
NPM ?= npm
LDFLAGS := -s -w
DESKTOP_TAGS := nomsgpack$(if $(filter Darwin,$(shell uname -s)), private_mac_apis,)

.PHONY: test test-race vet frontend build-desktop build-headless build-windows-headless build-windows-desktop dev-web clean

## Run all pure-Go unit & M1.5 end-to-end tests (strictly CGO_ENABLED=0)
test:
	CGO_ENABLED=0 $(GO) test -count=1 ./core/... ./pkg/... ./builtin/...

## Run race detector across concurrency-critical packages
test-race:
	$(GO) test -count=1 -race ./core/approval/... ./core/jobs/... ./core/session/... ./core/subagent/... ./core/channel/... ./core/kernel/...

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

## Launch Owl in local browser/SPA server mode on http://127.0.0.1:18420
dev-web: frontend
	CGO_ENABLED=0 $(GO) run -tags "headless nomsgpack" ./cmd/owl --web 127.0.0.1:18420

clean:
	rm -rf bin frontend/dist
