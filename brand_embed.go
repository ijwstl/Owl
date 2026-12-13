package owl

import _ "embed"

// EmbeddedBrandConfig holds the compile-time white-label configuration injected
// from the repository root brand.config.json.
//
//go:embed brand.config.json
var EmbeddedBrandConfig []byte

// EmbeddedAppIcon holds the 512x512 RGBA Owl desktop application icon.
//
//go:embed assets/owl-icon.png
var EmbeddedAppIcon []byte

// EmbeddedTrayIcon holds the compact Owl system tray icon.
//
//go:embed assets/owl-tray.png
var EmbeddedTrayIcon []byte
