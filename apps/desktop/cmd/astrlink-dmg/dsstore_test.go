package main

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func TestDMGRecordsBackground(t *testing.T) {
	bg := &dmgFile{
		volume: "App", volumeCreated: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		volumeSize: 1 << 20, volumeUUID: "D9E30581-4022-3881-B1F1-46F4D8210000",
		mount: "/Volumes/App", path: []string{".background", "background.tiff"},
		ids: []uint32{18, 19}, created: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
	}
	records := dmgRecords("App.app", layout, bg)
	if layout != (DMG{660, 432, 170, 190, 490, 190}) {
		t.Fatal(layout)
	}
	for _, expected := range []dsRecord{dsIconLocation("App.app", 170, 190), dsIconLocation("Applications", 490, 190)} {
		found := false
		for _, r := range records {
			if r.name == expected.name && bytes.Equal(r.value, expected.value) {
				found = true
			}
		}
		if !found {
			t.Fatal(expected)
		}
	}
	var icvp, pBBk, bwsp []byte
	for _, r := range records {
		switch r.code {
		case "icvp":
			icvp = r.value
		case "pBBk":
			pBBk = r.value
		case "bwsp":
			bwsp = r.value
		}
	}
	alias := bg.alias()
	if !bytes.Contains(icvp, alias) || !bytes.Contains(icvp, []byte("backgroundImageAlias")) {
		t.Error("icvp lacks the background's alias")
	}
	if int(binary.BigEndian.Uint16(alias[4:])) != len(alias) || !bytes.Contains(alias, []byte("/.background/background.tiff")) {
		t.Errorf("alias = %x", alias)
	}
	if !bytes.HasPrefix(pBBk, []byte("book")) || int(binary.LittleEndian.Uint32(pBBk[4:])) != len(pBBk) {
		t.Errorf("bookmark = %x", pBBk)
	}
	if !bytes.Contains(bwsp, []byte("{660, 432}")) {
		t.Error("the window is not the layout's size")
	}
	if _, err := dsStore(records); err != nil {
		t.Fatal(err)
	}
}
