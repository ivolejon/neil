// Package webassets embeds the local dashboard without a frontend build step.
package webassets

import (
	"embed"
	"io/fs"
)

//go:embed index.html app.js style.css
var files embed.FS

// FS contains the three public dashboard assets at the root.
var FS fs.FS = files
