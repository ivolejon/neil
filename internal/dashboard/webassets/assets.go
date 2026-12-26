// Package webassets embeds the local dashboard without a frontend build step.
package webassets

import (
	"embed"
	"io/fs"
)

//go:embed index.html app.js style.css design-tokens.css mesh.svg favicon.svg
var files embed.FS

// FS contains the public dashboard assets at the root.
var FS fs.FS = files
