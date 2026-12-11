// Package web embeds the browser client served by the analyzer.
// The patterns below must cover every non-Go file in this directory.
// TestEmbeddedUIMatchesDisk fails when a new asset is left out.
package web

import "embed"

//go:embed *.html *.css *.js *.svg *.json *.md *.webmanifest *.png *.webp *.gif *.ico
//go:embed vendor tour manual-images
var FS embed.FS
