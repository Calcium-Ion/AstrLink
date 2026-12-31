package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/drain"
)

func TestWriterHoldsAdmissionUntilCommitOrRollback(t *testing.T) {
	c := drain.Coordinator{Gate: drain.New(nil)}
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "writer.sqlite"), WithAdmission(c.Gate), WithLocalKey(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, finish := range []func(*sql.Tx) error{(*sql.Tx).Commit, (*sql.Tx).Rollback} {
		tx, err := store.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		r, err := c.AcquireDrainLease(t.Context(), time.Minute, 0)
		if err != nil || r.Decision != contract.DrainBusy {
			t.Fatal(r, err)
		}
		if err := finish(tx); err != nil {
			t.Fatal(err)
		}
		r, err = c.AcquireDrainLease(t.Context(), time.Minute, 0)
		if err != nil || r.Decision != contract.DrainAcquired {
			t.Fatal(r, err)
		}
		if _, err := store.db.ExecContext(t.Context(), "UPDATE audit_settings SET id = id"); err == nil {
			t.Fatal("write accepted while draining")
		}
		c.ReleaseDrainLease(r.Status.LeaseID)
	}
}
