package sqlite

import (
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	storagecontract "github.com/QuantumNous/astrlink/core/internal/storage"
)

func TestThreadLookupSkipsNewerMatchesFromOtherClientsAndTokens(t *testing.T) {
	store, _ := writerTestStore(t)
	start := time.Now().UTC()
	token, other := contract.AccessTokenID("token_one"), contract.AccessTokenID("token_two")
	for i, tc := range []struct {
		name   string
		client contract.ClientType
		token  *contract.AccessTokenID
	}{
		{"original", contract.ClientPi, &token},
		{"claude", contract.ClientClaudeCode, &token},
		{"other", contract.ClientPi, &other},
		{"anonymous", contract.ClientPi, nil},
	} {
		record := subagentRoot("request_"+tc.name, "session_"+tc.name, "", start.Add(time.Duration(i)*time.Second), 1, 1, "", "shared")
		record.ClientType, record.LocalAccessTokenID = tc.client, tc.token
		// Both the current cursor table and the legacy column can match.
		legacy := "shared"
		record.PreviousResponseID = &legacy
		if err := store.InsertRequestRecord(t.Context(), record); err != nil {
			t.Fatal(err)
		}
	}
	scope := storagecontract.SessionCursorScope{SamePrincipal: true, LocalAccessTokenID: &token, ClientType: contract.ClientPi}
	match, ok, err := store.FindSessionLink(t.Context(), contract.SessionCursorExplicit, []string{"shared"}, scope)
	if err != nil || !ok || match.SessionID != "session_original" {
		t.Fatalf("thread lookup = %+v, found %v, err %v", match, ok, err)
	}
}

func TestSessionBranchesAreIndependentOfSubagentsAndRetention(t *testing.T) {
	store, _ := writerTestStore(t)
	ctx := t.Context()
	start := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	root := subagentRoot("request_source", "session_source", "", start, 1, 1, "", "main")
	fork := subagentRoot("request_first", "session_branch", "", start.Add(time.Minute), 1, 1, "", "fork")
	fork.BranchFromSessionID = root.SessionID
	next := subagentRoot("request_next", "session_branch", "", start.Add(2*time.Minute), 2, 2, "", "fork")
	child := subagentRoot("request_child", "session_agent", "session_source", start.Add(3*time.Minute), 1, 1, "", "agent")
	nested := subagentRoot("request_nested", "session_nested", "", start.Add(4*time.Minute), 1, 1, "", "nested")
	nested.BranchFromSessionID = fork.SessionID
	for _, r := range []contract.RequestRecord{root, fork, next, child, nested} {
		if err := store.InsertRequestRecord(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	// Repeated snapshots cannot reparent a fork.
	fork.BranchFromSessionID = nested.SessionID
	if err := store.UpsertRequestRecord(ctx, fork); err != nil {
		t.Fatal(err)
	}
	detail := func(id string) contract.RequestSessionDetail {
		t.Helper()
		got, err := store.GetRequestSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := got.Validate(); err != nil {
			t.Fatal(err)
		}
		return got
	}
	source := detail("session_source")
	if source.BranchCount != 1 || len(source.Branches) != 1 || source.Branches[0].ID != "session_branch" ||
		!source.Branches[0].StartedAt.Equal(fork.StartedAt) || source.SubagentCount != 1 || source.WithSubagents == nil || source.WithSubagents.CallCount != 2 {
		t.Fatalf("source links or totals = %+v", source)
	}
	page, err := store.ListRequestSessions(ctx, storagecontract.RequestSessionListOptions{Limit: 1})
	if err != nil || len(page.Items) != 1 || page.Items[0].BranchFromSessionID == nil || *page.Items[0].BranchFromSessionID != "session_branch" {
		t.Fatalf("source outside page = %+v, %v", page, err)
	}
	until := start.Add(time.Second)
	page, err = store.ListRequestSessions(ctx, storagecontract.RequestSessionListOptions{To: &until})
	if err != nil || len(page.Items) != 1 || page.Items[0].BranchCount != 1 {
		t.Fatalf("branch outside filter = %+v, %v", page, err)
	}
	if err := store.DeleteRequestRecord(ctx, fork.ID); err != nil {
		t.Fatal(err)
	}
	branch := detail("session_branch")
	if branch.BranchFromSessionID == nil || *branch.BranchFromSessionID != "session_source" ||
		branch.CallCount != 1 || branch.BranchCount != 1 || branch.WithSubagents != nil {
		t.Fatalf("branch after first call expired = %+v", branch)
	}
	result, err := store.PurgeRequestRecords(ctx, contract.PurgeRequest{
		Scope: contract.PurgeScopeSessions, SessionIDs: []contract.SessionID{"session_source"}, Confirm: true,
	})
	if err != nil || result.DeletedRecords != 2 {
		t.Fatalf("source purge = %+v, %v", result, err)
	}
	// A snapshot arriving after a purge must not resurrect an orphan.
	next.BranchFromSessionID = root.SessionID
	if err := store.UpsertRequestRecord(ctx, next); err != nil {
		t.Fatal(err)
	}
	if branch := detail("session_branch"); branch.BranchFromSessionID != nil || branch.BranchCount != 1 {
		t.Fatalf("orphan link = %+v", branch)
	}
	if err := store.DeleteRequestRecord(ctx, nested.ID); err != nil {
		t.Fatal(err)
	}
	if branch := detail("session_branch"); branch.BranchCount != 0 || len(branch.Branches) != 0 {
		t.Fatalf("deleted branch = %+v", branch)
	}
}

func TestExplicitSubagentParentReplacesInferredBranch(t *testing.T) {
	store, _ := writerTestStore(t)
	ctx := t.Context()
	start := time.Now().UTC()
	source := subagentRoot("request_source", "session_source", "", start, 1, 1, "", "source")
	opener := subagentRoot("request_open", "session_child", "", start.Add(time.Minute), 1, 1, "", "child")
	opener.BranchFromSessionID = source.SessionID
	child := subagentRoot("request_child", "session_child", "session_source", start.Add(2*time.Minute), 1, 1, "", "child")
	// The last upsert represents the opening call's delayed final snapshot.
	for _, record := range []contract.RequestRecord{source, opener, child, opener} {
		if err := store.UpsertRequestRecord(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := store.GetRequestSession(ctx, "session_source")
	if err != nil || detail.BranchCount != 0 || detail.SubagentCount != 1 {
		t.Fatalf("source after receiving parent = %+v, %v", detail, err)
	}
}

func TestBranchResponseLookupRequiresAProducer(t *testing.T) {
	store, _ := writerTestStore(t)
	cursor := "resp_shared"
	r := subagentRoot("request_consumer", "session_consumer", "", time.Now().UTC(), 1, 1, "", cursor)
	r.PreviousResponseID = &cursor
	if err := store.InsertRequestRecord(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	scope := storagecontract.SessionCursorScope{SamePrincipal: true, ProducerOnly: true}
	if _, found, err := store.FindSessionLink(t.Context(), contract.SessionCursorExplicit, []string{cursor}, scope); err != nil || found {
		t.Fatalf("an inbound-only reference was treated as a source: %v %v", found, err)
	}
}
