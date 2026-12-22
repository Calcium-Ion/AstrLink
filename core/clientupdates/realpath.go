package clientupdates

import "path/filepath"

// resolvePath resolves every link in path, including Windows directory
// junctions. The path must exist.
func resolvePath(path string) (string, error) {
	if final, ok := finalPath(path); ok {
		return final, nil
	}
	return filepath.EvalSymlinks(path)
}
