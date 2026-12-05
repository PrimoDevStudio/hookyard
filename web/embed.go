// Package web embeds the built dashboard. Run `make web` to build it into
// web/dist before compiling the server.
package web

import "embed"

//go:embed all:dist
var Dist embed.FS
