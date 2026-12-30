// Package webassets holds the WebUI build embedded in the executable.
package webassets

import (
	"embed"
	"io/fs"
)

// Embedding the directory skips files starting with "_". Only the server
// template gets a separate explicit embed, outside the public filesystem.
//
//go:embed dist/_sign-in.html
var SignIn string

//go:embed dist
var embedded embed.FS

func Files() (fs.FS, error) {
	return fs.Sub(embedded, "dist")
}
