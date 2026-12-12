// Package web holds the HTML templates and static files. They are compiled
// into the program with //go:embed, so the server binary works from any
// folder and nothing has to be copied next to it.
package web

import "embed"

// FS contains templates/*.html and static/*.
//
//go:embed templates static
var FS embed.FS
