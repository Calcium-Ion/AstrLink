package updates

import (
	"testing"
	"time"
)

func TestConnectExactReleaseAndReceipt(t *testing.T) {
	h, _ := idleHarness(t)
	h.releases.publish("1.3.0-beta.1", true)
	h.releases.publish("1.2.0", false)
	prefs := h.m.Snapshot().Preferences
	for channel, want := range map[string]string{"stable": "1.2.0", "preview": "1.3.0-beta.1"} {
		got, err := h.m.ResolveRemote(t.Context(), channel)
		if err != nil || got != want {
			t.Fatalf("plan %s got %s %v", channel, got, err)
		}
	}
	if v, err := h.m.ResolveRemoteVersion(t.Context(), "stable", "v1.1.0"); err != nil || v != "1.1.0" {
		t.Fatal("exact plan", v, err)
	}
	c := h.m.Coordinator()
	var downloading, verifying bool
	h.m.cfg.Publish = func(s UpdateSnapshot) {
		st := c.Status()
		if st.OperationID == "exact" {
			downloading = downloading || s.Phase == PhaseDownloading && st.State == "downloading"
			verifying = verifying || s.Phase == PhaseReady && st.State == "verifying"
		}
	}
	for _, bad := range []string{"0.9.0", "1.2.1", "1.1.0+fake", "https://invalid.test"} {
		if _, err := h.m.ResolveRemoteVersion(t.Context(), "stable", bad); err == nil {
			t.Fatal("planned unavailable or lower version")
		}
		if _, err := c.BeginRemoteVersion(t.Context(), "invalid", bad); err == nil {
			t.Fatal("accepted unavailable or lower version")
		}
	}
	h.core.running = false
	h.m.cfg.CoreStopped = func() bool { return true }
	run, err := c.BeginRemoteVersion(t.Context(), "exact", "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.BeginRemoteVersion(t.Context(), "blocked", "1.2.0"); !IsBusy(err) {
		t.Fatal("accepted concurrent job")
	}
	status, err := run()
	if err != nil || status.State != "committed" || h.relaunched != 1 || deref(h.m.Snapshot().LatestVersion) != "1.1.0" {
		t.Fatal(status, err)
	}
	if !downloading || !verifying {
		t.Fatal("missing remote progress", downloading, verifying)
	}
	if h.m.Snapshot().Preferences != prefs {
		t.Fatal("changed local preferences")
	}
	h.m.cfg.CurrentVersion = "1.1.0"
	if _, err := h.m.VerifyPendingUpdate(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	result, err := h.m.LastResult()
	if err != nil || result == nil || result.Status != "succeeded" || result.OperationID != "exact" || result.Source != SourceRemote || result.FinishedAt == (time.Time{}) {
		t.Fatal("receipt", err)
	}
}
