//go:build !astrlink_assets

package main

import "io/fs"

func frontendAssets() fs.FS { return nil }
