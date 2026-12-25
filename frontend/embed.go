// Package frontend holds the built dashboard. Run "npm run build" in this folder
// first; without that the program works, but only has the API.
package frontend

import (
	"embed"
	"io/fs"
)

//go:embed all:dist unbuilt
var files embed.FS

// Site returns the dashboard, or a page that says how to build it.
func Site() fs.FS {
	folder := "dist"
	if _, err := fs.Stat(files, "dist/index.html"); err != nil {
		folder = "unbuilt"
	}
	site, err := fs.Sub(files, folder)
	if err != nil {
		panic(err) // only for an invalid name
	}
	return site
}
