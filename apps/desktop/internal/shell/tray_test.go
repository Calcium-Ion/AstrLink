package shell

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

func TestTrayVisibilityClicksAndAnchor(t *testing.T) {
	m, _, _ := testApp(t)
	clicked, unavailable := make(chan struct{}, 2), make(chan struct{}, 1)
	var tray *Tray
	err := worker(m, func() error {
		var err error
		tray, err = NewTray(TrayOptions{Title: "Usage", Click: func() { clicked <- struct{}{} }, Unavailable: func() { unavailable <- struct{}{} }})
		return err
	})
	if err != nil || !tray.Visible() {
		t.Fatalf("tray: %v", err)
	}
	if got := worker(m, tray.Bounds); got != (Rectangle{}) {
		t.Fatal("unexpected bounds before click")
	}
	b := core.Bounds{Origin: core.Point{X: -100, Y: 8}, Size: core.Size{Width: 22, Height: 18}}
	m.ClickTrayTitle("Usage", core.MouseButtonLeft, b)
	select {
	case <-clicked:
	case <-time.After(time.Second):
		t.Fatal("missing click")
	}
	if got := worker(m, tray.Bounds); got != rectangle(b) {
		t.Fatal(got)
	}
	if got := anchorWithGap(b, 2); got.Origin.Y != 6 || got.Size.Height != 22 {
		t.Fatal(got)
	}
	if _, patched := any(tray.tray).(secondaryTray); patched {
		m.ClickTrayTitle("Usage", core.MouseButtonRight, b)
		select {
		case <-clicked:
		case <-time.After(time.Second):
			t.Fatal("missing secondary click")
		}
	}
	m.SetTrayVisible("title:Usage", false)
	select {
	case <-unavailable:
	case <-time.After(time.Second):
		t.Fatal("missing visibility warning")
	}
	if tray.Visible() {
		t.Fatal("lost tray reported as usable")
	}
	m.SetTrayVisible("title:Usage", true)
	if !tray.Visible() {
		t.Fatal("tray did not recover")
	}
}
