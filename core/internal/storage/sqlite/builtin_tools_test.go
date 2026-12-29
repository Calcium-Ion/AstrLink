package sqlite

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
)

func TestToolKeyAndProfileRollBackTogether(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "tool-settings.sqlite"))
	defer store.Close()
	ctx := t.Context()
	save := func(id string) error {
		settings := contract.DefaultRoutingSettings()
		settings.BuiltinTools = &contract.BuiltinTools{
			WebSearch: contract.BuiltinTool{Enabled: true, ProfileID: id, Profiles: []contract.BuiltinToolProfile{{ID: id, Name: id, Backend: "external", BaseURL: "https://" + id + ".example"}}},
		}
		return store.UpdateRoutingSettingsWithToolKey(ctx, settings, "web_search/"+id, []byte("key-"+id))
	}
	if err := save("first"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `CREATE TRIGGER reject_routing_update BEFORE UPDATE ON routing_settings
 BEGIN SELECT RAISE(ABORT, 'injected routing failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := save("second"); err == nil {
		t.Fatal("expected the routing update to fail")
	}
	settings, err := store.GetRoutingSettings(ctx)
	if err != nil || settings.BuiltinTools.WebSearch.ProfileID != "first" {
		t.Fatalf("previous selection was lost: %v", err)
	}
	key, err := store.Get(ctx, "local://builtin-tool/web_search/first")
	defer clear(key)
	if err != nil || string(key) != "key-first" {
		t.Fatalf("original key was lost: %v", err)
	}
	if _, err := store.Get(ctx, "local://builtin-tool/web_search/second"); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("unexpected staged key: %v", err)
	}
}
