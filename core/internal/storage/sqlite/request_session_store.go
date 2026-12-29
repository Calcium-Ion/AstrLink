package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	storagecontract "github.com/QuantumNous/astrlink/core/internal/storage"
)

// maxSessionLinkValues bounds one lookup so a hostile history cannot turn the
// query into a scan over hundreds of bound parameters.
const maxSessionLinkValues = 64

// FindSessionLink picks the most recent root whose cursors of kind include one
// of values. Explicit cursors match in both directions and also against the
// legacy previous_response_id / output_response_id columns written before the
// cursor table existed; echo ids and fingerprints match only what a response
// produced. Children (demoted retries) never anchor a session.
func (store *Store) FindSessionLink(
	ctx context.Context,
	kind contract.SessionCursorKind,
	values []string,
	scope storagecontract.SessionCursorScope,
) (storagecontract.SessionLinkMatch, bool, error) {
	if !kind.Valid() {
		return storagecontract.SessionLinkMatch{}, false, fmt.Errorf("%w: session cursor kind", storagecontract.ErrInvalidArgument)
	}
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || len([]rune(value)) > contract.MaxProtocolCursorRunes {
			continue
		}
		cleaned = append(cleaned, value)
		if len(cleaned) == maxSessionLinkValues {
			break
		}
	}
	if len(cleaned) == 0 {
		return storagecontract.SessionLinkMatch{}, false, nil
	}
	query, args := sessionLinkQuery(kind, cleaned, scope)

	var (
		sessionID, turnUserFingerprint, value, status, parentSessionID, clientHost sql.NullString
		turnIndex, turnUserMessages                                                sql.NullInt64
	)
	err := store.db.QueryRowContext(ctx, query, args...).Scan(
		&sessionID, &turnIndex, &turnUserMessages, &turnUserFingerprint, &value, &status, &parentSessionID, &clientHost,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return storagecontract.SessionLinkMatch{}, false, nil
		}
		return storagecontract.SessionLinkMatch{}, false, fmt.Errorf("lookup session link: %w", err)
	}
	if !sessionID.Valid || sessionID.String == "" {
		return storagecontract.SessionLinkMatch{}, false, nil
	}
	id := contract.SessionID(sessionID.String)
	if err := id.Validate(); err != nil {
		return storagecontract.SessionLinkMatch{}, false, fmt.Errorf("%w: session %q", storagecontract.ErrInvalidRecord, sessionID.String)
	}
	match := storagecontract.SessionLinkMatch{
		SessionID: id, Value: value.String, Status: contract.RequestStatus(status.String),
		ClientHost: contract.ClientHost(clientHost.String),
	}
	if parentSessionID.Valid && parentSessionID.String != "" && parentSessionID.String != sessionID.String {
		parent := contract.SessionID(parentSessionID.String)
		match.ParentSessionID = &parent
	}
	if turnIndex.Valid && turnIndex.Int64 >= 1 {
		turn := int(turnIndex.Int64)
		match.TurnIndex = &turn
		if turnUserMessages.Valid && turnUserMessages.Int64 >= 0 {
			users := int(turnUserMessages.Int64)
			match.TurnUserMessages = &users
		}
		if turnUserFingerprint.Valid {
			match.TurnUserFingerprint = turnUserFingerprint.String
		}
	}
	return match, true, nil
}

// FindSessionTurn returns the newest root of a session: the turn state a
// helper call of that conversation keeps, its status and its parent link. ok
// is false for an unknown session.
func (store *Store) FindSessionTurn(
	ctx context.Context,
	sessionID contract.SessionID,
) (storagecontract.SessionLinkMatch, bool, error) {
	if err := sessionID.Validate(); err != nil {
		return storagecontract.SessionLinkMatch{}, false, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	var (
		turnUserFingerprint, status, parentSessionID, clientHost sql.NullString
		turnIndex, turnUserMessages                              sql.NullInt64
	)
	err := store.db.QueryRowContext(ctx, `SELECT turn_index, turn_user_messages, turn_user_fingerprint, status, parent_session_id, client_host
FROM request_records INDEXED BY request_records_session_turns_idx
WHERE parent_request_id IS NULL AND COALESCE(session_id, id) = ?
ORDER BY started_at DESC, id DESC LIMIT 1`, string(sessionID)).Scan(
		&turnIndex, &turnUserMessages, &turnUserFingerprint, &status, &parentSessionID, &clientHost,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return storagecontract.SessionLinkMatch{}, false, nil
	}
	if err != nil {
		return storagecontract.SessionLinkMatch{}, false, fmt.Errorf("find session turn: %w", err)
	}
	match := storagecontract.SessionLinkMatch{
		SessionID: sessionID, Status: contract.RequestStatus(status.String),
		ClientHost: contract.ClientHost(clientHost.String),
	}
	if turnIndex.Valid && turnIndex.Int64 >= 1 {
		turn := int(turnIndex.Int64)
		match.TurnIndex = &turn
		if turnUserMessages.Valid && turnUserMessages.Int64 >= 0 {
			users := int(turnUserMessages.Int64)
			match.TurnUserMessages = &users
		}
		match.TurnUserFingerprint = turnUserFingerprint.String
	}
	if parentSessionID.Valid && parentSessionID.String != "" && parentSessionID.String != string(sessionID) {
		parent := contract.SessionID(parentSessionID.String)
		match.ParentSessionID = &parent
	}
	return match, true, nil
}

func (store *Store) ListRequestSessions(
	ctx context.Context,
	options storagecontract.RequestSessionListOptions,
) (storagecontract.RequestSessionPage, error) {
	return cachedHistoryRead(ctx, store.db, &store.requestSessions, options, func(conn *sql.Conn) (storagecontract.RequestSessionPage, error) {
		return listRequestSessions(ctx, conn, &store.modelWindows, options)
	})
}

func listRequestSessions(
	ctx context.Context,
	reader historyReader,
	windows *modelWindowCache,
	options storagecontract.RequestSessionListOptions,
) (storagecontract.RequestSessionPage, error) {
	if options.Kind != "" && options.Kind != "inference" && options.Kind != "discovery" {
		return storagecontract.RequestSessionPage{}, fmt.Errorf("%w: kind must be inference or discovery", storagecontract.ErrInvalidArgument)
	}
	limit := options.Limit
	if limit == 0 {
		limit = defaultListLimit
	}
	if limit < 1 || limit > maxListLimit {
		return storagecontract.RequestSessionPage{}, fmt.Errorf(
			"%w: limit must be between 1 and %d",
			storagecontract.ErrInvalidArgument,
			maxListLimit,
		)
	}
	cursorStarted, cursorID, err := decodeRequestRecordCursor(options.Cursor)
	if err != nil {
		return storagecontract.RequestSessionPage{}, err
	}

	// A session's newest matching root places it in the list, so walking the
	// roots newest first meets the sessions in list order. Grouping every root
	// instead made each one-second poll read the whole history.
	query, args := requestSessionScan(options)
	started := time.Now()
	defer logSlowRequestList("request sessions list slow", started)
	rows, err := reader.QueryContext(ctx, query, args...)
	if err != nil {
		logRequestListFailure("request sessions list failed", err)
		return storagecontract.RequestSessionPage{}, fmt.Errorf("list request sessions: %w", err)
	}
	defer rows.Close()

	seen := make(map[string]struct{}, limit+1)
	matched := make([]sessionAggregate, 0, limit+1)
	for rows.Next() {
		var item sessionAggregate
		if err := rows.Scan(&item.id, &item.lastStartedAt); err != nil {
			logRequestListFailure("request sessions list failed", err)
			return storagecontract.RequestSessionPage{}, err
		}
		// Sessions arrive by their newest root. Past the last one the page
		// needs, only a session tied with it on time can still sort ahead.
		if len(matched) > limit && item.lastStartedAt < matched[limit].lastStartedAt {
			break
		}
		if _, ok := seen[item.id]; ok {
			continue
		}
		seen[item.id] = struct{}{}
		// Earlier pages hold sessions at or after the cursor, by their newest
		// root; an older root of theirs must not bring them back.
		if options.Cursor != "" && (item.lastStartedAt > cursorStarted ||
			item.lastStartedAt == cursorStarted && item.id >= cursorID) {
			continue
		}
		matched = append(matched, item)
	}
	if err := rows.Err(); err != nil {
		logRequestListFailure("request sessions list failed", err)
		return storagecontract.RequestSessionPage{}, fmt.Errorf("iterate request sessions: %w", err)
	}
	if err := rows.Close(); err != nil {
		return storagecontract.RequestSessionPage{}, err
	}
	// The same order as the cursor: newest first, then by descending id.
	slices.SortStableFunc(matched, func(left, right sessionAggregate) int {
		if order := strings.Compare(right.lastStartedAt, left.lastStartedAt); order != 0 {
			return order
		}
		return strings.Compare(right.id, left.id)
	})
	if len(matched) > limit+1 {
		matched = matched[:limit+1]
	}

	page := storagecontract.RequestSessionPage{Items: make([]contract.RequestSession, 0, limit)}
	if len(matched) > limit {
		matched = matched[:limit]
		last := matched[len(matched)-1]
		lastStarted, parseErr := time.Parse(time.RFC3339Nano, last.lastStartedAt)
		if parseErr != nil {
			return storagecontract.RequestSessionPage{}, fmt.Errorf(
				"%w: session cursor timestamp",
				storagecontract.ErrInvalidRecord,
			)
		}
		page.NextCursor = encodeRequestRecordCursor(lastStarted, contract.RequestID(last.id))
	}
	summaries, err := loadSessionSummaries(ctx, reader, matched)
	if err != nil {
		return storagecontract.RequestSessionPage{}, err
	}
	for _, item := range matched {
		page.Items = append(page.Items, summaries[item.id])
	}
	contexts, err := loadSessionRuntimes(ctx, reader, page.Items)
	if err != nil {
		return storagecontract.RequestSessionPage{}, err
	}
	if err := loadContextWindows(ctx, reader, windows, page.Items, contexts); err != nil {
		return storagecontract.RequestSessionPage{}, err
	}
	if err := loadSubagentCounts(ctx, reader, page.Items); err != nil {
		return storagecontract.RequestSessionPage{}, err
	}
	if err := loadBranchLinks(ctx, reader, page.Items); err != nil {
		return storagecontract.RequestSessionPage{}, err
	}
	return page, nil
}

// loadBranchLinks looks up both ends even if the other session is on a
// different page. Each session keeps its own position in the list.
func loadBranchLinks(ctx context.Context, reader historyReader, sessions []contract.RequestSession) error {
	if len(sessions) == 0 {
		return nil
	}
	byID := make(map[contract.SessionID]*contract.RequestSession, len(sessions))
	ids := make([]any, len(sessions))
	for i := range sessions {
		ids[i] = sessions[i].ID
		byID[sessions[i].ID] = &sessions[i]
	}
	keys := sessionPlaceholders(len(ids))
	rows, err := reader.QueryContext(ctx, `SELECT session_id, source_session_id, 0 FROM request_session_branches
WHERE session_id IN (`+keys+`)
UNION ALL
SELECT source_session_id, NULL, COUNT(*) FROM request_session_branches
WHERE source_session_id IN (`+keys+`) GROUP BY source_session_id`, append(ids, ids...)...)
	if err != nil {
		return fmt.Errorf("list session branches: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id contract.SessionID
		var source sql.NullString
		var count int
		if err := rows.Scan(&id, &source, &count); err != nil {
			return fmt.Errorf("scan session branch: %w", err)
		}
		if source.Valid {
			from := contract.SessionID(source.String)
			if err := from.Validate(); err != nil || from == id || byID[id].ParentSessionID != nil {
				return fmt.Errorf("%w: invalid branch source", storagecontract.ErrInvalidRecord)
			}
			byID[id].BranchFromSessionID = &from
		} else {
			byID[id].BranchCount = count
		}
	}
	return rows.Err()
}

// listSessionBranches reads only the first call and first available preview
// of each direct fork. A long branch need not be replayed to build the menu.
func listSessionBranches(ctx context.Context, reader historyReader, source contract.SessionID) ([]contract.SessionBranch, error) {
	rows, err := reader.QueryContext(ctx, `SELECT b.session_id, first.started_at,
    COALESCE((SELECT input_preview FROM request_records INDEXED BY request_records_session_turns_idx
              WHERE parent_request_id IS NULL AND COALESCE(session_id, id) = b.session_id
                AND input_preview <> '' ORDER BY started_at, id LIMIT 1), first.requested_model, '')
FROM request_session_branches b
JOIN request_records first ON first.id = (
    SELECT id FROM request_records INDEXED BY request_records_session_turns_idx
    WHERE parent_request_id IS NULL AND COALESCE(session_id, id) = b.session_id
    ORDER BY started_at, id LIMIT 1)
WHERE b.source_session_id = ?
ORDER BY first.started_at DESC, b.session_id DESC`, source)
	if err != nil {
		return nil, fmt.Errorf("list direct session branches: %w", err)
	}
	defer rows.Close()
	var branches []contract.SessionBranch
	for rows.Next() {
		var branch contract.SessionBranch
		var started string
		if err := rows.Scan(&branch.ID, &started, &branch.Title); err != nil {
			return nil, fmt.Errorf("scan direct session branch: %w", err)
		}
		branch.StartedAt, err = time.Parse(time.RFC3339Nano, started)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid branch timestamp", storagecontract.ErrInvalidRecord)
		}
		branch.Title = contract.ClampRunes(branch.Title, contract.MaxSessionTitleRunes)
		branches = append(branches, branch)
	}
	return branches, rows.Err()
}

// maxSubagentDepth bounds how many levels of subagents a walk follows.
const maxSubagentDepth = 8

// subagentParents walks down from roots through the conversations each one
// started as subagents, to maxSubagentDepth levels, and maps every
// conversation it meets to the one that started it. A root that another root
// started is a key too.
func subagentParents(ctx context.Context, reader historyReader, roots []string) (map[string]string, error) {
	parents := make(map[string]string)
	walked := make(map[string]struct{}, len(roots))
	frontier := make([]any, 0, len(roots))
	for _, id := range roots {
		if _, ok := walked[id]; !ok {
			walked[id] = struct{}{}
			frontier = append(frontier, id)
		}
	}
	for depth := 0; depth < maxSubagentDepth && len(frontier) > 0; depth++ {
		rows, err := reader.QueryContext(ctx, `SELECT DISTINCT parent_session_id, COALESCE(session_id, id) FROM request_records
WHERE parent_session_id IS NOT NULL AND parent_session_id IN (`+sessionPlaceholders(len(frontier))+`)
  AND parent_request_id IS NULL`, frontier...)
		if err != nil {
			return nil, fmt.Errorf("list subagent sessions: %w", err)
		}
		var next []any
		for rows.Next() {
			var parent, id string
			if err := rows.Scan(&parent, &id); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan subagent session: %w", err)
			}
			if _, ok := parents[id]; ok || id == parent {
				continue
			}
			parents[id] = parent
			if _, ok := walked[id]; !ok {
				walked[id] = struct{}{}
				next = append(next, id)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("iterate subagent sessions: %w", err)
		}
		rows.Close()
		frontier = next
	}
	return parents, nil
}

// loadSubagentCounts counts the conversations each of sessions started,
// theirs included.
func loadSubagentCounts(ctx context.Context, reader historyReader, sessions []contract.RequestSession) error {
	if len(sessions) == 0 {
		return nil
	}
	byID := make(map[string]*contract.RequestSession, len(sessions))
	ids := make([]string, len(sessions))
	for index := range sessions {
		byID[string(sessions[index].ID)] = &sessions[index]
		ids[index] = string(sessions[index].ID)
	}
	parents, err := subagentParents(ctx, reader, ids)
	if err != nil {
		return err
	}
	// Credit each subagent to every listed conversation above it.
	for id := range parents {
		seen := map[string]struct{}{id: {}}
		for parent, ok := parents[id]; ok; parent, ok = parents[parent] {
			if _, loop := seen[parent]; loop {
				break
			}
			seen[parent] = struct{}{}
			if session := byID[parent]; session != nil {
				session.SubagentCount++
			}
		}
	}
	return nil
}

// listSubagentSessions summarises the conversations root started, theirs
// included: each follows the one that started it, siblings oldest first.
func (store *Store) listSubagentSessions(ctx context.Context, root contract.SessionID) ([]contract.RequestSession, error) {
	parents, err := subagentParents(ctx, store.db, []string{string(root)})
	if err != nil {
		return nil, err
	}
	delete(parents, string(root))
	if len(parents) == 0 {
		return nil, nil
	}
	items := make([]sessionAggregate, 0, len(parents))
	for id := range parents {
		items = append(items, sessionAggregate{id: id})
	}
	summaries, err := loadSessionSummaries(ctx, store.db, items)
	if err != nil {
		return nil, err
	}
	// Nest by the parent each summary names, the one a client indents by;
	// one that names no conversation here hangs off root.
	children := make(map[contract.SessionID][]contract.RequestSession, len(summaries))
	for _, summary := range summaries {
		parent := root
		if summary.ParentSessionID != nil {
			if _, ok := summaries[string(*summary.ParentSessionID)]; ok {
				parent = *summary.ParentSessionID
			}
		}
		children[parent] = append(children[parent], summary)
	}
	for _, siblings := range children {
		slices.SortStableFunc(siblings, func(left, right contract.RequestSession) int {
			if order := left.StartedAt.Compare(right.StartedAt); order != 0 {
				return order
			}
			return strings.Compare(string(left.ID), string(right.ID))
		})
	}
	subagents := make([]contract.RequestSession, 0, len(summaries))
	var visit func(contract.SessionID)
	visit = func(parent contract.SessionID) {
		siblings := children[parent]
		delete(children, parent)
		for _, summary := range siblings {
			subagents = append(subagents, summary)
			visit(summary.ID)
		}
	}
	visit(root)
	contexts, err := store.loadSessionRuntimes(ctx, subagents)
	if err != nil {
		return nil, err
	}
	if err := loadContextWindows(ctx, store.db, &store.modelWindows, subagents, contexts); err != nil {
		return nil, err
	}
	return subagents, nil
}

// loadSessionTokens sums the tokens every call of sessions reported,
// retries included.
func loadSessionTokens(ctx context.Context, reader historyReader, sessions []contract.SessionID) (input, output int64, err error) {
	args := make([]any, len(sessions))
	for index, id := range sessions {
		args[index] = string(id)
	}
	rows, err := reader.QueryContext(ctx, `
SELECT COALESCE(SUM(json_extract(call.usage_json, '$.input_tokens')), 0),
       COALESCE(SUM(json_extract(call.usage_json, '$.output_tokens')), 0)
FROM request_records root INDEXED BY request_records_session_turns_idx
JOIN request_records call ON call.id = root.id OR call.parent_request_id = root.id
WHERE root.parent_request_id IS NULL AND COALESCE(root.session_id, root.id) IN (`+sessionPlaceholders(len(args))+`)
AND NOT `+builtinResultRecord("call"), args...)
	if err != nil {
		return 0, 0, fmt.Errorf("sum session tokens: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&input, &output); err != nil {
			return 0, 0, fmt.Errorf("scan session tokens: %w", err)
		}
	}
	return input, output, rows.Err()
}

// requestSessionScan selects the roots the options match, newest first. Its
// order comes from an index, so a reader that stops early reads only the
// newest roots.
func requestSessionScan(options storagecontract.RequestSessionListOptions) (string, []any) {
	query := strings.Builder{}
	query.WriteString(`
SELECT COALESCE(session_id, id), started_at
FROM request_records
WHERE parent_request_id IS NULL`)
	args := make([]any, 0, 16)
	// Classify in SQL so discovery traffic cannot consume call-list pages.
	if options.Kind != "" {
		if options.Kind == "discovery" {
			query.WriteString(` AND input_protocol IN (?, ?)`)
		} else {
			query.WriteString(` AND input_protocol NOT IN (?, ?)`)
		}
		args = append(args, string(contract.ProtocolOpenAIModels), string(contract.ProtocolGoogleModels))
	}
	if options.From != nil {
		query.WriteString(` AND started_at >= ?`)
		args = append(args, options.From.UTC().Format(time.RFC3339Nano))
	}
	if options.To != nil {
		query.WriteString(` AND started_at < ?`)
		args = append(args, options.To.UTC().Format(time.RFC3339Nano))
	}
	appendAccessTokenFilter(&query, &args, options.LocalAccessTokenIDs)
	appendModelFilter(&query, &args, options.Models)
	if options.Protocol != nil {
		query.WriteString(` AND input_protocol = ?`)
		args = append(args, string(*options.Protocol))
	}
	if options.ServiceID != nil {
		query.WriteString(` AND service_id = ?`)
		args = append(args, string(*options.ServiceID))
	}
	if options.Status != nil {
		query.WriteString(` AND status = ?`)
		args = append(args, string(*options.Status))
	}
	query.WriteString(` ORDER BY started_at DESC, id DESC`)
	return query.String(), args
}

func (store *Store) GetRequestSession(
	ctx context.Context,
	rawID string,
) (contract.RequestSessionDetail, error) {
	id := contract.SessionID(rawID)
	if err := id.Validate(); err != nil {
		return contract.RequestSessionDetail{}, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}

	turns, err := store.listSessionTurns(ctx, string(id))
	if err != nil {
		return contract.RequestSessionDetail{}, err
	}
	if len(turns) == 0 {
		record, getErr := store.GetRequestRecord(ctx, contract.RequestID(rawID))
		if getErr != nil {
			return contract.RequestSessionDetail{}, getErr
		}
		if record.ParentRequestID != nil {
			return contract.RequestSessionDetail{}, fmt.Errorf("%w: session %q", storagecontract.ErrNotFound, rawID)
		}
		if record.SessionID != nil && string(*record.SessionID) != rawID {
			return store.GetRequestSession(ctx, string(*record.SessionID))
		}
		turns = []contract.RequestRecord{record}
	}
	session, err := sessionFromTurns(turns)
	if err != nil {
		return contract.RequestSessionDetail{}, err
	}
	sessions := []contract.RequestSession{session}
	contexts, err := store.loadSessionRuntimes(ctx, sessions)
	if err != nil {
		return contract.RequestSessionDetail{}, err
	}
	if err := loadContextWindows(ctx, store.db, &store.modelWindows, sessions, contexts); err != nil {
		return contract.RequestSessionDetail{}, err
	}
	// Cost and the context view are worked out for a detail only: they read
	// the billing ledger and price every cache miss.
	ledger, err := store.loadSessionLedger(ctx, session.ID)
	if err != nil {
		return contract.RequestSessionDetail{}, err
	}
	if sessions[0].Cost, err = sessionCost(ledger); err != nil {
		return contract.RequestSessionDetail{}, fmt.Errorf("%w: session cost: %v", storagecontract.ErrInvalidRecord, err)
	}
	subagents, err := store.listSubagentSessions(ctx, session.ID)
	if err != nil {
		return contract.RequestSessionDetail{}, err
	}
	sessions[0].SubagentCount = len(subagents)
	if err := loadBranchLinks(ctx, store.db, sessions); err != nil {
		return contract.RequestSessionDetail{}, err
	}
	detail := contract.RequestSessionDetail{RequestSession: sessions[0], Turns: turns, Subagents: subagents}
	if detail.BranchCount > 0 {
		detail.Branches, err = listSessionBranches(ctx, store.db, session.ID)
		if err != nil {
			return contract.RequestSessionDetail{}, err
		}
		detail.BranchCount = len(detail.Branches)
	}
	if len(subagents) > 0 {
		totals := &contract.SessionTotals{CallCount: session.CallCount}
		tree := []contract.SessionID{session.ID}
		for _, subagent := range subagents {
			totals.CallCount += subagent.CallCount
			tree = append(tree, subagent.ID)
		}
		if totals.InputTokens, totals.OutputTokens, err = loadSessionTokens(ctx, store.db, tree); err != nil {
			return contract.RequestSessionDetail{}, err
		}
		detail.WithSubagents = totals
	}
	if entry := contexts[string(session.ID)]; entry != nil && len(entry.fold.main) > 0 {
		detail.Context = sessionContextDetail(entry.calls, entry.fold, turns, ledger)
	}
	return detail, nil
}

// Model time is the union of actual call runtimes, including demoted retry
// attempts. Root records contain only the final attempt's latency. Overlapping
// calls count once and idle gaps between calls never count. Calls still running
// end at "now", so they merge with any finished call they overlap into one
// final block; clients add the elapsed time since its start once, instead of
// once per running call.
//
// The same pass sums each session's token usage and folds its root calls
// into the context it carries; the calls it returns, by session, feed a
// detail's context view.
func (store *Store) loadSessionRuntimes(ctx context.Context, sessions []contract.RequestSession) (map[string]*sessionContextCalls, error) {
	return loadSessionRuntimes(ctx, store.db, sessions)
}

func loadSessionRuntimes(ctx context.Context, reader historyReader, sessions []contract.RequestSession) (map[string]*sessionContextCalls, error) {
	if len(sessions) == 0 {
		return nil, nil
	}
	byID := make(map[string]*contract.RequestSession, len(sessions))
	performance := make(map[string]*sessionPerformance, len(sessions))
	runtimes := make(map[string][]runtimeInterval, len(sessions))
	usage := make(map[string]*sessionUsageTotals, len(sessions))
	contexts := make(map[string]*sessionContextCalls, len(sessions))
	args := make([]any, len(sessions))
	for i := range sessions {
		session := &sessions[i]
		session.ActiveRequestStarts = make([]time.Time, 0)
		byID[string(session.ID)] = session
		performance[string(session.ID)] = &sessionPerformance{}
		usage[string(session.ID)] = &sessionUsageTotals{}
		contexts[string(session.ID)] = &sessionContextCalls{}
		args[i] = string(session.ID)
	}
	rows, err := reader.QueryContext(ctx, sessionRuntimeQuery(len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("load session runtimes: %w", err)
	}
	defer rows.Close()
	var id, startedAt, status string
	var completedAt, errorCode, rootModel, contextMarks sql.NullString
	var latency sql.NullInt64
	var rootID, callID, protocol string
	var turn, firstToken, outputTokens sql.NullInt64
	var inputTokens, cacheRead, cacheWrite, cacheWrite1h sql.NullInt64
	var streaming bool
	var incomplete sql.NullBool
	for rows.Next() {
		if err := rows.Scan(&id, &startedAt, &completedAt, &status, &latency, &errorCode,
			&rootID, &turn, &callID, &protocol, &streaming, &firstToken, &outputTokens, &incomplete,
			&inputTokens, &cacheRead, &cacheWrite, &cacheWrite1h, &rootModel, &contextMarks); err != nil {
			return nil, fmt.Errorf("scan session runtime: %w", err)
		}
		session := byID[id]
		started, err := time.Parse(time.RFC3339Nano, startedAt)
		if err != nil {
			return nil, fmt.Errorf("parse session runtime start: %w", err)
		}
		reported := inputTokens.Valid || outputTokens.Valid
		if reported {
			usage[id].observe(inputTokens.Int64, outputTokens.Int64, cacheRead, cacheWrite)
		}
		if callID == rootID {
			call := newContextCall(callID, started, protocol, rootModel, reported, inputTokens, cacheRead, cacheWrite, cacheWrite1h)
			call.readMarks(contextMarks)
			contexts[id].calls = append(contexts[id].calls, call)
		}
		record := contract.RequestRecord{ID: contract.RequestID(callID), StartedAt: started,
			InputProtocol: contract.ProtocolID(protocol), Streaming: streaming}
		if firstToken.Valid {
			value := int(firstToken.Int64)
			record.FirstTokenMs = &value
		}
		if latency.Valid {
			value := int(latency.Int64)
			record.LatencyMs = &value
		}
		if outputTokens.Valid {
			record.Usage = &contract.Usage{OutputTokens: int(outputTokens.Int64), BillingIncomplete: incomplete.Bool}
		}
		if errorCode.Valid {
			record.Error = &contract.ErrorSummary{Code: errorCode.String}
		}
		if completedAt.Valid && errorCode.String != "core_interrupted" {
			completed, err := time.Parse(time.RFC3339Nano, completedAt.String)
			if err != nil {
				return nil, fmt.Errorf("parse session runtime completion: %w", err)
			}
			record.CompletedAt = &completed
		}
		performance[id].observe(rootID, int(turn.Int64), record)
		switch {
		case latency.Valid:
			runtimes[id] = append(runtimes[id], runtimeInterval{
				start: started,
				end:   started.Add(time.Duration(max(0, latency.Int64)) * time.Millisecond),
			})
		case completedAt.Valid:
			// Startup recovery timestamps say when the interruption was discovered,
			// not when execution stopped. Unknown runtime must not include downtime.
			if errorCode.String == "core_interrupted" {
				continue
			}
			ended := *record.CompletedAt
			if ended.Before(started) {
				ended = started
			}
			runtimes[id] = append(runtimes[id], runtimeInterval{start: started, end: ended})
		case status == string(contract.RequestStatusPending):
			session.ActiveRequestStarts = append(session.ActiveRequestStarts, started)
			runtimes[id] = append(runtimes[id], runtimeInterval{start: started, open: true})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate session runtimes: %w", err)
	}
	for id, session := range byID {
		session.DurationMs, session.RunningSince = mergeRuntimeIntervals(runtimes[id])
		performance[id].apply(session)
		// Calls arrive in index order; a long session would spill a sort by
		// start time to disk on every poll, and only these starts need it.
		slices.SortFunc(session.ActiveRequestStarts, time.Time.Compare)
		usage[id].apply(session)
		entry := contexts[id]
		sortContextCalls(entry.calls)
		entry.fold = foldContext(entry.calls)
		applyContextFold(session, entry.fold)
	}
	return contexts, nil
}

// runtimeInterval is one call's runtime. A call still running has no end: it
// extends into the future, so every later interval overlaps it.
type runtimeInterval struct {
	start time.Time
	end   time.Time
	open  bool
}

// mergeRuntimeIntervals returns the total length of the finished intervals
// outside the open block, and that block's start. Intervals are sorted by start
// and merged while they overlap. Every running call reaches into the future, so
// they form one final block; a finished call that overlaps it extends its start
// backwards, which also removes the overlap from the total.
func mergeRuntimeIntervals(intervals []runtimeInterval) (int64, *time.Time) {
	slices.SortFunc(intervals, func(left, right runtimeInterval) int {
		return left.start.Compare(right.start)
	})
	var (
		total                int64
		blockStart, blockEnd time.Time
		blockOpen, merged    bool
	)
	closeBlock := func() {
		if !blockOpen {
			total += blockEnd.Sub(blockStart).Milliseconds()
		}
	}
	for _, interval := range intervals {
		if !merged {
			blockStart, blockEnd, blockOpen, merged = interval.start, interval.end, interval.open, true
			continue
		}
		if blockOpen || !interval.start.After(blockEnd) {
			if interval.end.After(blockEnd) {
				blockEnd = interval.end
			}
			blockOpen = blockOpen || interval.open
			continue
		}
		closeBlock()
		blockStart, blockEnd, blockOpen = interval.start, interval.end, interval.open
	}
	if !merged {
		return 0, nil
	}
	if blockOpen {
		return total, &blockStart
	}
	closeBlock()
	return total, nil
}

type sessionAggregate struct {
	id            string
	lastStartedAt string
}

func logRequestListFailure(op string, err error) {
	if err == nil {
		return
	}
	log.Printf("%s: %v", op, err)
}

func logSlowRequestList(op string, started time.Time) {
	elapsed := time.Since(started)
	if elapsed < slowListAfter {
		return
	}
	log.Printf("%s: %s", op, elapsed.Round(time.Millisecond))
}

// Lists need one summary per session, not a retained RequestRecord per call.
// Read only summary fields and fold them in index order.
const requestSessionSummaryColumns = `
    id, COALESCE(session_id, id), started_at, completed_at, status, input_protocol,
    requested_model, reasoning_effort, service_id, local_access_token_id,
    http_status, turn_index, input_preview,
    (SELECT COUNT(*) FROM request_records children
     WHERE children.parent_request_id = request_records.id), model_redirect_json, client_type, client_host,
    ` + requestACPCallColumn + `, privacy_decision,
    output_json, parent_session_id, reasoning_effort_update`

// sessionSummaryQuery reads the root turns of sessions, each session's in
// time order. Without statistics SQLite takes `parent_request_id IS NULL`,
// true of nearly every row, for the selective term and scans every root, so
// the session index is named. Its own order needs no sort.
func sessionSummaryQuery(sessions int) string {
	return `SELECT` + requestSessionSummaryColumns + `
FROM request_records INDEXED BY request_records_session_turns_idx
WHERE parent_request_id IS NULL AND COALESCE(session_id, id) IN (` + sessionPlaceholders(sessions) + `)
ORDER BY COALESCE(session_id, id), started_at ASC, id ASC`
}

// sessionRuntimeQuery reads every call of sessions, retries included, in no
// particular order; see sessionSummaryQuery for the index.
func sessionRuntimeQuery(sessions int) string {
	return `
SELECT COALESCE(root.session_id, root.id), call.started_at, call.completed_at,
       call.status, call.latency_ms, json_extract(call.error_json, '$.code'),
       root.id, root.turn_index, call.id, call.input_protocol, call.streaming, call.first_token_ms,
       json_extract(call.usage_json, '$.output_tokens'), json_extract(call.usage_json, '$.billing_incomplete'),
       json_extract(call.usage_json, '$.input_tokens'), json_extract(` + requestUsageColumn("call") + `, '$.cache_read_tokens'),
       json_extract(call.usage_json, '$.cache_write_tokens'), json_extract(call.usage_json, '$.cache_write_1h_tokens'),
       root.requested_model,
       CASE WHEN call.id = root.id
            THEN json_extract(root.context_json, '$.helper', '$.summary', '$.compacted', '$.failed_repeats') END
FROM request_records root INDEXED BY request_records_session_turns_idx
JOIN request_records call ON call.id = root.id OR call.parent_request_id = root.id
WHERE root.parent_request_id IS NULL AND COALESCE(root.session_id, root.id) IN (` + sessionPlaceholders(sessions) + `)
AND NOT ` + builtinResultRecord("call")
}

func sessionPlaceholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

func loadSessionSummaries(ctx context.Context, reader historyReader, items []sessionAggregate) (map[string]contract.RequestSession, error) {
	result := make(map[string]contract.RequestSession, len(items))
	if len(items) == 0 {
		return result, nil
	}
	args := make([]any, len(items))
	for i, item := range items {
		args[i] = item.id
	}
	rows, err := reader.QueryContext(ctx, sessionSummaryQuery(len(items)), args...)
	if err != nil {
		return nil, fmt.Errorf("list session summaries: %w", err)
	}
	defer rows.Close()
	var id, sessionID, startedAt, status, protocol string
	var completedAt, model, reasoning, service, token, preview, redirect, client, clientHost, acpCallID, decision, output, parent, reasoningUpdate sql.NullString
	// The latest call's output, decoded once per session rather than per call.
	var latestOutput string
	var httpStatus, turn sql.NullInt64
	var children int
	var current contract.RequestSession
	var previousTurn sql.NullInt64
	var hadSuccess bool
	finish := func() error {
		if current.ID == "" {
			return nil
		}
		if current.Title == "" && current.RequestedModel != nil {
			current.Title = contract.ClampRunes(*current.RequestedModel, contract.MaxSessionTitleRunes)
		}
		if current.Status == contract.SessionStatusCancelled && hadSuccess {
			current.Status = contract.SessionStatusInterrupted
		}
		if latestOutput != "" {
			current.Output = &contract.OutputActivity{}
			if err := json.Unmarshal([]byte(latestOutput), current.Output); err != nil {
				return fmt.Errorf("%w: session output", storagecontract.ErrInvalidRecord)
			}
		}
		if err := current.Validate(); err != nil {
			return fmt.Errorf("%w: session summary: %v", storagecontract.ErrInvalidRecord, err)
		}
		result[string(current.ID)] = current
		return nil
	}
	for rows.Next() {
		if err := rows.Scan(&id, &sessionID, &startedAt, &completedAt, &status, &protocol,
			&model, &reasoning, &service, &token, &httpStatus, &turn, &preview,
			&children, &redirect, &client, &clientHost, &acpCallID, &decision, &output, &parent, &reasoningUpdate); err != nil {
			return nil, err
		}
		if string(current.ID) != sessionID {
			if err := finish(); err != nil {
				return nil, err
			}
			current = contract.RequestSession{ID: contract.SessionID(sessionID)}
			previousTurn, hadSuccess = sql.NullInt64{}, false
		}
		started, err := time.Parse(time.RFC3339Nano, startedAt)
		if err != nil {
			return nil, fmt.Errorf("%w: session timestamp", storagecontract.ErrInvalidRecord)
		}
		record := contract.RequestRecord{ID: contract.RequestID(id), StartedAt: started,
			Status: contract.RequestStatus(status), InputProtocol: contract.ProtocolID(protocol),
			Audit: contract.NotCapturedAuditSummary(), ClientType: contract.ClientType(client.String),
			ClientHost: contract.ClientHost(clientHost.String)}
		if completedAt.Valid {
			completed, err := time.Parse(time.RFC3339Nano, completedAt.String)
			if err != nil {
				return nil, fmt.Errorf("%w: session completion", storagecontract.ErrInvalidRecord)
			}
			record.CompletedAt = &completed
		}
		if model.Valid {
			record.RequestedModel = &model.String
		}
		if reasoning.Valid {
			record.ReasoningEffort = &reasoning.String
		}
		if service.Valid {
			value := contract.ServiceID(service.String)
			record.ServiceID = &value
		}
		if token.Valid {
			value := contract.AccessTokenID(token.String)
			record.LocalAccessTokenID = &value
		}
		if httpStatus.Valid {
			value := int(httpStatus.Int64)
			record.HTTPStatus = &value
		}
		if preview.Valid {
			record.InputPreview = &preview.String
		}
		if turn.Valid {
			value := int(turn.Int64)
			record.TurnIndex = &value
		}
		if decision.Valid {
			value := contract.PrivacyDecision(decision.String)
			record.PrivacyDecision = &value
		}
		if redirect.Valid {
			record.ModelRedirect = &contract.RequestModelRedirect{}
			if err := json.Unmarshal([]byte(redirect.String), record.ModelRedirect); err != nil {
				return nil, fmt.Errorf("%w: session model redirect", storagecontract.ErrInvalidRecord)
			}
		}
		if err := record.Validate(); err != nil {
			return nil, fmt.Errorf("%w: session call: %v", storagecontract.ErrInvalidRecord, err)
		}
		if current.CallCount == 0 {
			current.StartedAt = started
		}
		if !turn.Valid || !previousTurn.Valid || turn.Int64 != previousTurn.Int64 {
			current.TurnCount++
		}
		previousTurn = turn
		current.CallCount += 1 + children
		if current.Title == "" && preview.String != "" {
			current.Title = contract.ClampRunes(preview.String, contract.MaxSessionTitleRunes)
		}
		current.LastStartedAt, current.CompletedAt = started, record.CompletedAt
		current.Status = contract.SessionStatusFromRequest(record.EffectiveStatus())
		hadSuccess = hadSuccess || record.EffectiveStatus() == contract.RequestStatusSucceeded
		current.InputProtocol, current.ClientType = record.InputProtocol, record.ClientType
		if acpCallID.Valid {
			current.ACPCallID = acpCallID.String
		}
		if record.ClientHost != "" {
			current.ClientHost = record.ClientHost
		}
		current.RequestedModel, current.ReasoningEffort, current.ReasoningUpdate = nil, nil, nil
		// NullString is reused by Scan; retain independent values only for the
		// latest row instead of allocating and retaining every historical call.
		if model.Valid {
			value := model.String
			current.RequestedModel = &value
		}
		if reasoning.Valid {
			value := reasoning.String
			current.ReasoningEffort = &value
		}
		if reasoningUpdate.Valid {
			value := reasoningUpdate.String
			current.ReasoningUpdate = &value
		}
		current.ServiceID, current.LocalAccessTokenID = record.ServiceID, record.LocalAccessTokenID
		current.ModelRedirect = record.ModelRedirect
		current.PrivacyWarned = current.PrivacyWarned || decision.String == string(contract.PrivacyDecisionWarn)
		if current.ParentSessionID == nil && parent.Valid && parent.String != "" && parent.String != sessionID {
			value := contract.SessionID(parent.String)
			current.ParentSessionID = &value
		}
		latestOutput = output.String
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := finish(); err != nil {
		return nil, err
	}
	return result, nil
}

func (store *Store) listSessionTurns(ctx context.Context, sessionOrRequestID string) ([]contract.RequestRecord, error) {
	rows, err := store.db.QueryContext(ctx, `SELECT`+requestRecordSelectColumns+`
FROM request_records
WHERE parent_request_id IS NULL AND COALESCE(session_id, id) = ?
ORDER BY started_at ASC, id ASC`, sessionOrRequestID)
	if err != nil {
		return nil, fmt.Errorf("list session turns: %w", err)
	}
	defer rows.Close()
	turns := make([]contract.RequestRecord, 0, 4)
	for rows.Next() {
		record, err := scanRequestRecord(rows)
		if err != nil {
			return nil, err
		}
		turns = append(turns, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate session turns: %w", err)
	}
	return turns, nil
}

func sessionFromTurns(turns []contract.RequestRecord) (contract.RequestSession, error) {
	if len(turns) == 0 {
		return contract.RequestSession{}, fmt.Errorf("%w: empty session", storagecontract.ErrInvalidRecord)
	}
	first := turns[0]
	latest := turns[len(turns)-1]
	id := contract.SessionID(latest.ID)
	if latest.SessionID != nil {
		id = *latest.SessionID
	} else if first.SessionID != nil {
		id = *first.SessionID
	}
	title := ""
	for _, turn := range turns {
		if turn.InputPreview != nil && *turn.InputPreview != "" {
			title = contract.ClampRunes(*turn.InputPreview, contract.MaxSessionTitleRunes)
			break
		}
	}
	if title == "" && latest.RequestedModel != nil && *latest.RequestedModel != "" {
		title = contract.ClampRunes(*latest.RequestedModel, contract.MaxSessionTitleRunes)
	}
	callCount := 0
	warned := false
	var parent *contract.SessionID
	var clientHost contract.ClientHost
	var acpCallID string
	for _, turn := range turns {
		callCount += 1 + turn.ChildCount
		if turn.PrivacyDecision != nil && *turn.PrivacyDecision == contract.PrivacyDecisionWarn {
			warned = true
		}
		if turn.ACPCallID != "" {
			acpCallID = turn.ACPCallID
		}
		if turn.ClientHost != "" {
			clientHost = turn.ClientHost
		}
		if parent == nil && turn.ParentSessionID != nil && *turn.ParentSessionID != id {
			value := *turn.ParentSessionID
			parent = &value
		}
	}
	session := contract.RequestSession{
		ClientType:         latest.ClientType,
		ClientHost:         clientHost,
		ACPCallID:          acpCallID,
		ID:                 id,
		Title:              title,
		StartedAt:          first.StartedAt,
		LastStartedAt:      latest.StartedAt,
		CompletedAt:        latest.CompletedAt,
		TurnCount:          countUserTurns(turns),
		CallCount:          callCount,
		Status:             sessionStatus(turns, latest),
		RequestedModel:     latest.RequestedModel,
		ModelRedirect:      latest.ModelRedirect,
		Output:             latest.Output,
		ReasoningEffort:    latest.ReasoningEffort,
		InputProtocol:      latest.InputProtocol,
		ServiceID:          latest.ServiceID,
		LocalAccessTokenID: latest.LocalAccessTokenID,
		PrivacyWarned:      warned,
		ParentSessionID:    parent,
	}
	if err := session.Validate(); err != nil {
		return contract.RequestSession{}, fmt.Errorf("%w: session %q: %v", storagecontract.ErrInvalidRecord, id, err)
	}
	return session, nil
}

// sessionStatus reports the conversation outcome from its last call, except
// that a trailing client abort cannot erase answers already delivered: an
// agent loop the operator stops after fifty successful calls is interrupted,
// not cancelled. Cancelled stays for a conversation that produced nothing.
// This mirrors the record-level rule in ingress, where a cancel never
// downgrades a call that already succeeded. A trailing failure or block is
// left alone, because those are what the operator needs to see first.
func sessionStatus(turns []contract.RequestRecord, latest contract.RequestRecord) contract.SessionStatus {
	status := contract.SessionStatusFromRequest(latest.EffectiveStatus())
	if status != contract.SessionStatusCancelled {
		return status
	}
	for _, turn := range turns {
		if turn.EffectiveStatus() == contract.RequestStatusSucceeded {
			return contract.SessionStatusInterrupted
		}
	}
	return status
}

// countUserTurns counts user turns from records in time order. Consecutive
// records sharing a turn_index are one turn (an agent loop); a record without
// a turn_index is its own turn, as every record was before turn_index existed.
// A turn_index that falls back to an earlier value also starts a new turn: the
// client trimmed its history, and the conversation moved on regardless.
func countUserTurns(turns []contract.RequestRecord) int {
	count := 0
	var previous *int
	for index, turn := range turns {
		switch {
		case index == 0, turn.TurnIndex == nil, previous == nil, *turn.TurnIndex != *previous:
			count++
		}
		previous = turn.TurnIndex
	}
	return count
}
