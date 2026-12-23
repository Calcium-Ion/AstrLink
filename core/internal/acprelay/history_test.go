package acprelay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestActivityPagesKeepEveryCallAcrossRestart(t *testing.T) {
	r := emptyRelay(t)
	c := &connection{hello: hello{Mode: "stdio", Client: "Zed", Agent: "oi"}, name: "oi"}
	oldest := r.addTurn(c, "1", "s1", "/project", "long running call")
	want := []string{oldest.ID}
	var failures []string
	for i := range 87 {
		call := r.addTurn(c, "2", "s2", "/project", "repeated task")
		want = append(want, call.ID)
		state := "completed"
		if i%3 == 0 {
			state = "failed"
			failures = append(failures, call.ID)
		}
		r.finish(call, state)
	}
	slices.Reverse(want)
	slices.Reverse(failures)
	snapshot := r.Snapshot()
	if snapshot.Activity.Total != len(want) || snapshot.Activity.Failed != len(failures) ||
		len(snapshot.Turns) != activityPageSize+1 || snapshot.Turns[activityPageSize].ID != oldest.ID {
		t.Fatalf("poll lost totals or an active call: %+v (%d rows)", snapshot.Activity, len(snapshot.Turns))
	}
	// Inserts between pages must not duplicate or displace rows already seen.
	extra := r.addTurn(c, "3", "s3", "/project", "new call")
	r.finish(extra, "completed")
	page, err := r.activityPage(t.Context(), snapshot.Turns[activityPageSize-1].ID, false)
	if err != nil || len(page.Turns) != activityPageSize || page.Turns[0].ID != want[activityPageSize] {
		t.Fatalf("unstable cursor: %v", err)
	}
	// Simulate an interrupted call with no final update from the process.
	r.Close()
	next, err := start(t.Context(), r.instance, r.path, r.settings, r.cipher, r.locate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(next.Close)
	if s := next.Snapshot(); s.Activity.Total != len(want)+1 || s.Activity.Failed != len(failures) || len(s.Turns) != activityPageSize {
		t.Fatalf("restored totals: %+v (%d rows)", s.Activity, len(s.Turns))
	}
	for filter, ids := range map[string][]string{"all": append([]string{extra.ID}, want...), "failed": failures} {
		before := ""
		var got []string
		for {
			request := httptest.NewRequest(http.MethodGet, "/?view=history&filter="+filter+"&before="+before, nil)
			rec := httptest.NewRecorder()
			next.Management(rec, request)
			var page activityPage
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Turns) == 0 || len(page.Turns) > activityPageSize {
				t.Fatalf("%s page: %d %s", filter, rec.Code, rec.Body.String())
			}
			for _, call := range page.Turns {
				if call.Ended == nil || call.Permission != nil || call.ID == oldest.ID && call.State != "cancelled" {
					t.Fatalf("restored live call: %+v", call)
				}
				got = append(got, call.ID)
			}
			if !page.More {
				break
			}
			if len(got) >= len(ids) {
				t.Fatal("unexpected continuation")
			}
			before = got[len(got)-1]
		}
		if !slices.Equal(got, ids) {
			t.Fatalf("%s lost or duplicated calls: got %d, want %d", filter, len(got), len(ids))
		}
	}
	for _, query := range []string{"filter=all&before=bad", "filter=unexpected"} {
		rec := httptest.NewRecorder()
		next.Management(rec, httptest.NewRequest(http.MethodGet, "/?view=history&"+query, nil))
		if rec.Code != 400 {
			t.Fatalf("accepted %s", query)
		}
	}
}
