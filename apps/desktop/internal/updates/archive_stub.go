package updates

import (
	"context"
	"errors"
)

// ArchiveUpdater verifies and installs signed AstrLink update archives.
// Replaced by the full implementation in archive.go.
type ArchiveUpdater struct {
	CurrentVersion string
	PublicKey      string
	Target         string
	AppPath        string
}

var _ Updater = ArchiveUpdater{}

func (ArchiveUpdater) Check(context.Context, []byte, Opener) (Installer, error) {
	return nil, errors.New("archive updater not yet wired")
}
