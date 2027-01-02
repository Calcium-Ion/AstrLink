package scene

import "time"

var hideOptions = [...]struct {
	id       MenuID
	duration time.Duration
}{
	{"hide5m", 5 * time.Minute}, {"hide15m", 15 * time.Minute}, {"hide30m", 30 * time.Minute},
	{"hide1h", time.Hour}, {"hide2h", 2 * time.Hour}, {"hide4h", 4 * time.Hour},
}

// PetVisibility reports both reasons independently so cancelling a timer
// never places the pet on top of a full-screen application.
type PetVisibility struct {
	HiddenUntil int64 `json:"hidden_until"`
	Fullscreen  bool  `json:"fullscreen"`
}

func (v PetVisibility) Hidden() bool { return v.HiddenUntil != 0 || v.Fullscreen }

func (e *PetEngine) visibility() PetVisibility {
	return PetVisibility{
		HiddenUntil: e.memo.HiddenUntil,
		// Finish a drag onto another display before hiding its drop target.
		Fullscreen: e.cfg.Pet.HideOnFullscreen && e.geometry.Fullscreen && e.press == nil,
	}
}

func (e *PetEngine) setHiddenUntil(until int64) {
	if e.memo.HiddenUntil != until {
		e.memo.HiddenUntil = until
		e.markDirty()
	}
}
