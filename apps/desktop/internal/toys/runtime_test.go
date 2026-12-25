package toys

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFeedCadence(t *testing.T) {
	now := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	var since []string
	tokens := 0
	r := Runtime{deps: Deps{
		Now: func() time.Time { return now },
		Activity: func(ctx context.Context, from string) (json.RawMessage, bool) {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("no shared deadline")
			}
			since = append(since, from)
			return json.RawMessage(`{"calls":[]}`), len(since) != 3
		},
		Today: func(context.Context) (*Today, bool) {
			tokens++
			return &Today{Tokens: int64(tokens * 1000)}, tokens != 3
		},
	}}
	var state feedState
	for i, want := range []int64{1000, 1000, 0, 2000, 2000, 2000} {
		got := r.readFeed(t.Context(), &state)
		if want == 0 && got != nil || want != 0 && (got == nil || got.Today.Tokens != want) {
			t.Fatalf("read %d: %+v", i, got)
		}
		now = now.Add(10 * time.Second)
	}
	if tokens != 3 || since[0] != "2026-11-11T09:53:00.000Z" {
		t.Fatal(tokens, since)
	}
}

func TestDebugSample(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "toys-debug.json"), []byte(`{"sample":true,"away_after":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	r := Runtime{deps: Deps{ConfigDir: dir, Debug: true}}
	if !r.readFeed(t.Context(), &feedState{}).Sample {
		t.Fatal("missing sample")
	}
	if x, _ := awayWaits(r.debugOverrides().AwayAfter); x != 5 {
		t.Fatal(x)
	}
	r.deps.Debug = false
	if r.readFeed(t.Context(), &feedState{}) != nil {
		t.Fatal("debug enabled in release")
	}
}
