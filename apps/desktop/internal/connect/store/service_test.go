package store

import (
	"errors"
	"net/netip"
	"reflect"
	"testing"
)

func TestSettingsAndRekeyHashAreCheckpointed(t *testing.T) {
	for _, table := range []string{"local_settings", "pending_rekeys"} {
		t.Run(table, func(t *testing.T) {
			ctx := t.Context()
			s := newStore(t)
			if err := s.CreateGroup(ctx); err != nil {
				t.Fatal(err)
			}
			policy := LocalSettings{ApprovedLAN: []LANNetwork{{Interface: "wifi", Prefix: netip.MustParsePrefix("192.168.0.0/24")}}, LocalConfirmBeforeSync: true, RelayMode: "official"}
			if err := s.SaveSettings(ctx, policy, nil, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Rekey(ctx); err != nil {
				t.Fatal(err)
			}
			rows, err := s.PendingRekeys(ctx)
			if err != nil || len(rows) != 1 || len(rows[0].ReadTokenHash) != 43 {
				t.Fatal("missing atomic creation hash", err)
			}
			clear(rows)
			got, err := s.LocalSettings(ctx)
			if err != nil || got == nil || !reflect.DeepEqual(*got, policy) {
				t.Fatal("missing local policy")
			}
			gen, received, applied, err := s.SyncWatermark(ctx)
			if err != nil || gen != 2 || received != 0 || applied != 0 {
				t.Fatal("generation watermark")
			}
			sql := "DELETE FROM local_settings"
			if table == "pending_rekeys" {
				sql = "UPDATE pending_rekeys SET read_token_hash=NULL"
			}
			if _, err := s.db.Exec(sql); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Snapshot(ctx); !errors.Is(err, ErrReviewRequired) {
				t.Fatal("tampering undetected", err)
			}
		})
	}
}

func TestPendingCancellationIsCheckpointed(t *testing.T) {
	ctx := t.Context()
	s, peer := newStore(t), newStore(t)
	if err := s.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, s, peer)
	id := snapshot(t, peer).Device.Identity.DeviceID()
	op := NewOperationID().String()
	if err := s.QueueCancellation(ctx, id, op); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("DELETE FROM pending_cancels"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PendingCancellations(ctx); !errors.Is(err, ErrReviewRequired) {
		t.Fatal("lost cancellation was not detected", err)
	}
}
