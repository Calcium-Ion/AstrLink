//go:build astrlink_assets

package main

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var frontend embed.FS

func frontendAssets() fs.FS {
	assets, err := fs.Sub(frontend, "dist")
	if err != nil {
		panic(err)
	}
	return assets
}
