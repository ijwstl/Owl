package owl

import (
	"embed"
	"io/fs"
)

//go:embed all:frontend/dist
var embeddedFrontendRaw embed.FS

// FrontendDistFS returns the embedded production React bundle rooted at frontend/dist.
func FrontendDistFS() fs.FS {
	sub, err := fs.Sub(embeddedFrontendRaw, "frontend/dist")
	if err != nil {
		return embeddedFrontendRaw
	}
	return sub
}
