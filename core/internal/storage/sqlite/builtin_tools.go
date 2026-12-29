package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
)

func (store *Store) builtinCredential(ctx context.Context, ref secretstore.Ref, operation string, secret []byte) ([]byte, error) {
	kind := strings.TrimPrefix(string(ref), "local://builtin-tool/")
	if !contract.ValidBuiltinToolCredentialID(kind) {
		return nil, fmt.Errorf("invalid tool credential reference")
	}
	switch operation {
	case "put":
		return nil, store.putToolCredential(ctx, store.db, kind, secret)
	case "delete":
		_, err := store.db.ExecContext(ctx, `DELETE FROM builtin_tool_credentials WHERE kind=?`, kind)
		return nil, err
	default:
		var value []byte
		var sealed bool
		err := store.db.QueryRowContext(ctx, `SELECT credential_value, sealed FROM builtin_tool_credentials WHERE kind=?`, kind).Scan(&value, &sealed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, secretstore.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		return store.openSecret(builtinToolCredentialsTable, kind, value, sealed)
	}
}

// Profile removal and key removal commit together. Changing the selected ID
// or disabling a tool must keep keys for every saved service.
func removeUnusedToolCredentials(ctx context.Context, tx *sql.Tx, next *contract.BuiltinTools) error {
	var document string
	if err := tx.QueryRowContext(ctx, `SELECT document_json FROM routing_settings WHERE id = 1`).Scan(&document); err != nil {
		return err
	}
	var old struct {
		Tools *contract.BuiltinTools `json:"builtin_tools"`
	}
	if err := json.Unmarshal([]byte(document), &old); err != nil {
		return err
	}
	remaining := toolCredentialIDs(next)
	for id := range toolCredentialIDs(old.Tools) {
		if remaining[id] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM builtin_tool_credentials WHERE kind=?`, id); err != nil {
			return err
		}
	}
	return nil
}

func toolCredentialIDs(tools *contract.BuiltinTools) map[string]bool {
	ids := map[string]bool{}
	if tools == nil {
		return ids
	}
	for kind, tool := range map[string]contract.BuiltinTool{"web_search": tools.WebSearch, "image_generation": tools.ImageGeneration} {
		if tool.Backend == "external" {
			ids[contract.BuiltinToolCredentialID(kind, tool.ProfileID)] = true
		}
		for _, profile := range tool.Profiles {
			if profile.Backend == "external" {
				ids[contract.BuiltinToolCredentialID(kind, profile.ID)] = true
			}
		}
	}
	return ids
}

func (store *Store) putToolCredential(ctx context.Context, db executor, kind string, secret []byte) error {
	if err := validateCredential(secret); err != nil {
		return err
	}
	sealed, err := store.keys.sealColumn(builtinToolCredentialsTable, kind, secret)
	if err != nil {
		return fmt.Errorf("seal tool credential: %w", err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO builtin_tool_credentials(kind, credential_value, sealed) VALUES (?, ?, 1) ON CONFLICT(kind) DO UPDATE SET credential_value=excluded.credential_value, sealed=1`, kind, sealed)
	return err
}
