package migrate

// DefaultMigrations stores versioned configuration while keeping recoverable
// secrets out of generic JSON documents. Provider credentials and local access
// token values live only in their dedicated secret tables.
func DefaultMigrations() []Migration {
	return []Migration{
		{
			Version: 1,
			Name:    "initial_configuration",
			Statements: []string{
				`CREATE TABLE endpoints (
    id TEXT PRIMARY KEY,
    document_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
)`,
				`CREATE TABLE routes (
    id TEXT PRIMARY KEY,
    document_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
)`,
				`CREATE TABLE policies (
    id TEXT PRIMARY KEY,
    document_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
)`,
			},
		},
		{
			Version: 2,
			Name:    "local_endpoint_credentials",
			Statements: []string{
				`CREATE TABLE endpoint_credentials (
    endpoint_id TEXT PRIMARY KEY REFERENCES endpoints(id) ON DELETE CASCADE,
    credential_value BLOB NOT NULL CHECK(length(credential_value) BETWEEN 1 AND 16384),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
)`,
			},
		},
		{
			Version: 3,
			Name:    "persistent_local_access_tokens",
			Statements: []string{
				`CREATE TABLE local_access_tokens (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 64),
    name_key TEXT NOT NULL UNIQUE CHECK(length(name_key) BETWEEN 1 AND 64),
    token_hash BLOB NOT NULL UNIQUE CHECK(length(token_hash) = 32),
    token_hint TEXT NOT NULL CHECK(length(token_hint) BETWEEN 7 AND 32),
    source TEXT NOT NULL CHECK(source IN ('system_default', 'user')),
    created_at TEXT NOT NULL
)`,
				`CREATE TABLE local_access_token_secrets (
    token_id TEXT PRIMARY KEY REFERENCES local_access_tokens(id) ON DELETE CASCADE,
    token_value TEXT NOT NULL CHECK(length(token_value) = 48)
)`,
				`CREATE TABLE local_access_token_bootstrap_state (
    singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
    completed_at TEXT NOT NULL
)`,
			},
		},
		{
			Version: 4,
			Name:    "default_privacy_policy",
			Statements: []string{
				`INSERT OR IGNORE INTO policies (id, document_json, created_at, updated_at)
VALUES (
    'policy_privacy_default',
    '{"id":"policy_privacy_default","name":"隐私保护","enabled":false,"priority":0,"detector":"regex","min_confidence":0.8,"match":{},"request_action":"redact","response_action":"allow","response_restore":true}',
    strftime('%Y-%m-%dT%H:%M:%fZ', 'now'),
    strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
)`,
			},
		},
		{
			Version: 5,
			Name:    "selectable_local_privacy_models",
			Statements: []string{
				`CREATE TABLE privacy_model_installations (
    id TEXT PRIMARY KEY,
    document_json TEXT NOT NULL,
    manifest_identity TEXT,
    manifest_sha256 TEXT,
    manifest_json TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CHECK (
        (manifest_identity IS NULL AND manifest_sha256 IS NULL AND manifest_json IS NULL)
        OR
        (manifest_identity IS NOT NULL AND manifest_sha256 IS NOT NULL AND manifest_json IS NOT NULL)
    )
)`,
				`UPDATE policies
SET document_json = json_set(
    json_set(
        document_json,
        '$.detector',
        CASE json_extract(document_json, '$.detector')
            WHEN 'openai_privacy_filter' THEN 'local_model'
            ELSE json_extract(document_json, '$.detector')
        END
    ),
    '$.local_model_id',
    CASE json_extract(document_json, '$.detector')
        WHEN 'openai_privacy_filter' THEN 'model_de5ac42e03b4af887b31a7645d3ce111'
        ELSE NULL
    END
)
WHERE id = 'policy_privacy_default'`,
			},
		},
		{
			Version: 6,
			Name:    "privacy_model_display_metadata",
			Statements: []string{
				`UPDATE privacy_model_installations
SET document_json = json_set(
    document_json,
    '$.catalog_source',
    CASE json_extract(document_json, '$.catalog_id')
        WHEN 'catalog_openai_privacy_filter' THEN 'official'
        WHEN 'catalog_sheltron_ettin_32m' THEN 'community'
        WHEN 'catalog_nym_pii_multilingual_small' THEN 'community'
        ELSE NULL
    END,
    '$.license',
    CASE json_extract(document_json, '$.catalog_id')
        WHEN 'catalog_openai_privacy_filter' THEN 'Apache-2.0'
        WHEN 'catalog_sheltron_ettin_32m' THEN 'Apache-2.0'
        WHEN 'catalog_nym_pii_multilingual_small' THEN 'MIT'
        ELSE json_extract(document_json, '$.license')
    END,
    '$.languages',
    CASE json_extract(document_json, '$.catalog_id')
        WHEN 'catalog_openai_privacy_filter' THEN json('["en"]')
        WHEN 'catalog_sheltron_ettin_32m' THEN json('["en"]')
        WHEN 'catalog_nym_pii_multilingual_small' THEN json('["multilingual","cjk"]')
        ELSE json(COALESCE(json_extract(document_json, '$.languages'), '[]'))
    END
)`,
			},
		},
		{
			Version: 7,
			Name:    "privacy_response_restore",
			Statements: []string{
				`UPDATE policies
SET document_json = json_set(document_json, '$.response_restore', json('true'))
WHERE id = 'policy_privacy_default'
  AND json_extract(document_json, '$.response_restore') IS NULL`,
			},
		},
		{
			Version: 8,
			Name:    "request_records_metadata",
			Statements: []string{
				`CREATE TABLE request_records (
    id TEXT PRIMARY KEY,
    started_at TEXT NOT NULL,
    completed_at TEXT,
    status TEXT NOT NULL CHECK(status IN ('pending', 'succeeded', 'failed', 'cancelled', 'blocked')),
    input_protocol TEXT NOT NULL,
    requested_model TEXT,
    streaming INTEGER NOT NULL CHECK(streaming IN (0, 1)),
    route_id TEXT,
    endpoint_id TEXT,
    local_access_token_id TEXT,
    plan_json TEXT,
    http_status INTEGER,
    latency_ms INTEGER,
    usage_json TEXT,
    error_json TEXT,
    audit_json TEXT NOT NULL,
    created_at TEXT NOT NULL
)`,
				`CREATE INDEX request_records_started_at_idx ON request_records (started_at)`,
				`CREATE INDEX request_records_endpoint_id_idx ON request_records (endpoint_id)`,
			},
		},
		{
			Version: 9,
			Name:    "opt_in_encrypted_body_audit",
			Statements: []string{
				`CREATE TABLE audit_settings (
    id INTEGER PRIMARY KEY CHECK(id = 1),
    request_body_enabled INTEGER NOT NULL CHECK(request_body_enabled IN (0, 1)),
    response_content_enabled INTEGER NOT NULL CHECK(response_content_enabled IN (0, 1)),
    request_body_max_bytes INTEGER NOT NULL,
    response_content_max_bytes INTEGER NOT NULL,
    metadata_retention_days INTEGER NOT NULL,
    content_retention_days INTEGER NOT NULL,
    extensions_json TEXT,
    updated_at TEXT NOT NULL
)`,
				`INSERT INTO audit_settings (
    id, request_body_enabled, response_content_enabled,
    request_body_max_bytes, response_content_max_bytes,
    metadata_retention_days, content_retention_days, extensions_json, updated_at
) VALUES (
    1, 0, 0, 1048576, 4194304, 30, 7, NULL,
    strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
)`,
				`CREATE TABLE audit_blobs (
    request_id TEXT NOT NULL REFERENCES request_records(id) ON DELETE CASCADE,
    direction TEXT NOT NULL CHECK(direction IN ('request', 'response')),
    media_type TEXT NOT NULL,
    nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    truncated INTEGER NOT NULL CHECK(truncated IN (0, 1)),
    captured_bytes INTEGER NOT NULL CHECK(captured_bytes >= 0),
    created_at TEXT NOT NULL,
    UNIQUE(request_id, direction)
)`,
				`CREATE INDEX audit_blobs_created_at_idx ON audit_blobs (created_at)`,
			},
		},
		{
			Version: 10,
			Name:    "http_metadata_capture",
			// SQLite cannot ALTER a CHECK constraint, so audit_blobs is
			// rebuilt to accept the http_meta direction (ADR 0008). The
			// runner executes migrations in one transaction, so a partial
			// rebuild is never observable.
			Statements: []string{
				`CREATE TABLE audit_blobs_new (
    request_id TEXT NOT NULL REFERENCES request_records(id) ON DELETE CASCADE,
    direction TEXT NOT NULL CHECK(direction IN ('request', 'response', 'http_meta')),
    media_type TEXT NOT NULL,
    nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    truncated INTEGER NOT NULL CHECK(truncated IN (0, 1)),
    captured_bytes INTEGER NOT NULL CHECK(captured_bytes >= 0),
    created_at TEXT NOT NULL,
    UNIQUE(request_id, direction)
)`,
				`INSERT INTO audit_blobs_new SELECT * FROM audit_blobs`,
				`DROP TABLE audit_blobs`,
				`ALTER TABLE audit_blobs_new RENAME TO audit_blobs`,
				`CREATE INDEX audit_blobs_created_at_idx ON audit_blobs (created_at)`,
				`ALTER TABLE audit_settings
    ADD COLUMN http_meta_enabled INTEGER NOT NULL DEFAULT 1 CHECK(http_meta_enabled IN (0, 1))`,
			},
		},
		{
			Version: 11,
			Name:    "subscription_accounts",
			Statements: []string{
				`CREATE TABLE subscription_accounts (
    id TEXT PRIMARY KEY,
    document_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
)`,
			},
		},
		{
			Version: 12,
			Name:    "unified_api_services",
			Statements: []string{
				`CREATE TABLE services (
    id TEXT PRIMARY KEY,
    document_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
)`,
				`INSERT INTO services (id, document_json, created_at, updated_at)
SELECT
    id,
    json_object(
        'id', id,
        'name', json_extract(document_json, '$.name'),
        'kind', json_extract(document_json, '$.kind'),
        'enabled', json(CASE WHEN json_extract(document_json, '$.enabled') THEN 'true' ELSE 'false' END),
        'capabilities', json(COALESCE(json_extract(document_json, '$.capabilities'), '[]')),
        'http', json_object(
            'base_url', json_extract(document_json, '$.base_url'),
            'auth', json(COALESCE(json_extract(document_json, '$.auth'), '{}')),
            'credential_ref', replace(
                COALESCE(json_extract(document_json, '$.credential_ref'), ''),
                'local://endpoint/',
                'local://service/'
            )
        ),
        'created_at', created_at,
        'updated_at', updated_at
    ),
    created_at,
    updated_at
FROM endpoints`,
				`INSERT INTO services (id, document_json, created_at, updated_at)
SELECT
    id,
    json_object(
        'id', id,
        'name', json_extract(document_json, '$.display_name'),
        'kind', 'codex_subscription',
        'enabled', json('true'),
        'capabilities', json(COALESCE(json_extract(document_json, '$.capabilities'), '[]')),
        'subscription', json_object(
            'provider', json_extract(document_json, '$.provider'),
            'status', json_extract(document_json, '$.status'),
            'account_hint', COALESCE(json_extract(document_json, '$.account_hint'), ''),
            'provider_account_id', COALESCE(json_extract(document_json, '$.provider_account_id'), ''),
            'credential_ref', COALESCE(json_extract(document_json, '$.credential_ref'), ''),
            'authorization_boundary', COALESCE(json_extract(document_json, '$.authorization_boundary'), ''),
            'token_expires_at', json_extract(document_json, '$.token_expires_at'),
            'last_refresh_at', json_extract(document_json, '$.last_refresh_at'),
            'last_error', json_extract(document_json, '$.last_error')
        ),
        'created_at', COALESCE(json_extract(document_json, '$.created_at'), created_at),
        'updated_at', COALESCE(json_extract(document_json, '$.updated_at'), updated_at)
    ),
    created_at,
    updated_at
FROM subscription_accounts
WHERE json_extract(document_json, '$.status') IN ('connected', 'needs_reauth')
  AND COALESCE(json_extract(document_json, '$.credential_ref'), '') <> ''`,
				`CREATE TABLE service_credentials (
    service_id TEXT PRIMARY KEY REFERENCES services(id) ON DELETE CASCADE,
    credential_value BLOB NOT NULL CHECK(length(credential_value) BETWEEN 1 AND 16384),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
)`,
				`INSERT INTO service_credentials (service_id, credential_value, created_at, updated_at)
SELECT endpoint_id, credential_value, created_at, updated_at
FROM endpoint_credentials`,
				`DROP TABLE endpoint_credentials`,
				`DROP TABLE endpoints`,
				`DROP TABLE subscription_accounts`,
				`DROP INDEX request_records_endpoint_id_idx`,
				`ALTER TABLE request_records RENAME COLUMN endpoint_id TO service_id`,
				`CREATE INDEX request_records_service_id_idx ON request_records (service_id)`,
			},
		},
		{
			Version: 13,
			Name:    "privacy_restore_diagnostics",
			Statements: []string{
				`ALTER TABLE request_records ADD COLUMN privacy_restore_json TEXT`,
			},
		},
		{
			Version: 14,
			Name:    "independent_upstream_attempt_records",
			// Roots keep a stable client-call id; failed retries are demoted to
			// independent child rows. Audit directions expand for per-attempt
			// upstream request/response/http_meta capture.
			Statements: []string{
				`ALTER TABLE request_records ADD COLUMN parent_request_id TEXT REFERENCES request_records(id) ON DELETE CASCADE`,
				`ALTER TABLE request_records ADD COLUMN attempt_index INTEGER NOT NULL DEFAULT 1 CHECK(attempt_index >= 0)`,
				`CREATE INDEX request_records_parent_id_idx ON request_records (parent_request_id)`,
				`CREATE INDEX request_records_parent_attempt_idx ON request_records (parent_request_id, attempt_index)`,
				`CREATE TABLE audit_blobs_new (
    request_id TEXT NOT NULL REFERENCES request_records(id) ON DELETE CASCADE,
    direction TEXT NOT NULL CHECK(direction IN (
        'request', 'response', 'http_meta',
        'upstream_request', 'upstream_response', 'upstream_http_meta'
    )),
    media_type TEXT NOT NULL,
    nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    truncated INTEGER NOT NULL CHECK(truncated IN (0, 1)),
    captured_bytes INTEGER NOT NULL CHECK(captured_bytes >= 0),
    created_at TEXT NOT NULL,
    UNIQUE(request_id, direction)
)`,
				`INSERT INTO audit_blobs_new SELECT * FROM audit_blobs`,
				`DROP TABLE audit_blobs`,
				`ALTER TABLE audit_blobs_new RENAME TO audit_blobs`,
				`CREATE INDEX audit_blobs_created_at_idx ON audit_blobs (created_at)`,
			},
		},
		{
			Version: 15,
			Name:    "service_level_model_allowlists",
			Statements: []string{
				`UPDATE services
SET document_json = json_set(
    document_json,
    '$.models', json('[]'),
    '$.capabilities', json(COALESCE((
        SELECT json_group_array(json(json_remove(value, '$.models')))
        FROM json_each(services.document_json, '$.capabilities')
    ), '[]'))
)`,
				`UPDATE services
SET document_json = json_set(
    document_json,
    '$.capabilities',
    json('[{"protocol":"openai.responses","mode":"native","streaming":true},{"protocol":"openai.responses.compact","mode":"native","streaming":false},{"protocol":"openai.models","mode":"native","streaming":false}]')
)
WHERE json_extract(document_json, '$.kind') = 'codex_subscription'`,
			},
		},
		{
			Version: 16,
			Name:    "privacy_policy_custom_regex_rules",
			Statements: []string{
				`UPDATE policies
SET document_json = json_set(
    document_json,
    '$.regex_source',
    COALESCE(json_extract(document_json, '$.regex_source'), 'builtin'),
    '$.custom_regex_rules',
    COALESCE(json_extract(document_json, '$.custom_regex_rules'), json('[]'))
)
WHERE id = 'policy_privacy_default'`,
			},
		},
		{
			Version: 17,
			Name:    "merge_passthrough_capability_modes",
			Statements: []string{
				`UPDATE services
SET document_json = json_set(
    document_json,
    '$.capabilities',
    json(COALESCE((
        SELECT json_group_array(json(json_set(value, '$.mode', 'native')))
        FROM (
            SELECT MIN(value) AS value
            FROM json_each(services.document_json, '$.capabilities')
            GROUP BY json_extract(value, '$.protocol')
        )
    ), '[]'))
)`,
				`UPDATE routes
SET document_json = json_set(
    document_json,
    '$.targets',
    json((
        SELECT json_group_array(
            json(
                CASE json_extract(value, '$.plan_type')
                    WHEN 'delegated' THEN json_set(value, '$.plan_type', 'native')
                    ELSE value
                END
            )
        )
        FROM json_each(routes.document_json, '$.targets')
    ))
)
WHERE json_type(document_json, '$.targets') = 'array'`,
			},
		},
		{
			Version: 18,
			Name:    "request_session_trajectory",
			Statements: []string{
				`ALTER TABLE request_records ADD COLUMN session_id TEXT`,
				`ALTER TABLE request_records ADD COLUMN previous_response_id TEXT`,
				`ALTER TABLE request_records ADD COLUMN output_response_id TEXT`,
				`ALTER TABLE request_records ADD COLUMN input_preview TEXT`,
				`ALTER TABLE request_records ADD COLUMN events_json TEXT`,
				`CREATE INDEX request_records_session_id_idx ON request_records (session_id)`,
				`CREATE INDEX request_records_output_response_id_idx ON request_records (output_response_id)`,
			},
		},
		{
			Version: 19,
			Name:    "privacy_allowlist_and_restore_defaults",
			// kind_rules is deliberately not seeded here: an absent list is
			// filled from the code defaults on read, so the shipped per-kind
			// defaults stay in one place instead of being duplicated in SQL.
			//
			// The allowlist cannot work that way, because an empty list has to
			// keep meaning "allow nothing" for an operator who cleared it.
			//
			// The booleans are written explicitly because absent and false are
			// indistinguishable after JSON decoding, and an install that left
			// them absent would silently lose tool-argument restoration.
			Statements: []string{
				`UPDATE policies
SET document_json = json_set(
    document_json,
    '$.allowlist_rules',
    COALESCE(json_extract(document_json, '$.allowlist_rules'), json('[
        {"type":"domain_suffix","value":"localhost"},
        {"type":"domain_suffix","value":"github.com"},
        {"type":"domain_suffix","value":"githubusercontent.com"},
        {"type":"cidr","value":"127.0.0.0/8"},
        {"type":"cidr","value":"::1/128"},
        {"type":"cidr","value":"10.0.0.0/8"},
        {"type":"cidr","value":"172.16.0.0/12"},
        {"type":"cidr","value":"192.168.0.0/16"},
        {"type":"cidr","value":"169.254.0.0/16"}
    ]')),
    '$.restore_tool_arguments',
    json(CASE
        WHEN json_extract(document_json, '$.restore_tool_arguments') IS NULL THEN 'true'
        WHEN json_extract(document_json, '$.restore_tool_arguments') THEN 'true'
        ELSE 'false'
    END),
    '$.placeholder_notice',
    json(CASE
        WHEN json_extract(document_json, '$.placeholder_notice') IS NULL THEN 'true'
        WHEN json_extract(document_json, '$.placeholder_notice') THEN 'true'
        ELSE 'false'
    END)
)
WHERE id = 'policy_privacy_default'`,
			},
		},
		{
			Version: 20,
			Name:    "service_disabled_model_list",
			// An absent list decodes to nil and would re-encode as JSON null,
			// so existing documents are seeded with an empty array to keep the
			// stored shape identical to what the control API now returns.
			Statements: []string{
				`UPDATE services
SET document_json = json_set(
    document_json,
    '$.disabled_models',
    COALESCE(json_extract(document_json, '$.disabled_models'), json('[]'))
)`,
			},
		},
		{
			Version: 21,
			Name:    "drop_service_disabled_models",
			Statements: []string{
				`UPDATE services
SET document_json = json_remove(document_json, '$.disabled_models')`,
			},
		},
		{
			Version: 22,
			Name:    "conversation_cursors_and_turns",
			// Typed session cursors (ADR 0015). One record stores every value
			// that can link it to others: explicit ids the request named, and
			// echo ids / keyed fingerprints its response produced. The legacy
			// previous_response_id / output_response_id columns stay in place
			// and are still consulted for explicit lookups; they are not
			// backfilled into this table.
			Statements: []string{
				`CREATE TABLE request_record_cursors (
    request_id TEXT NOT NULL REFERENCES request_records(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK(kind IN ('explicit', 'echo_id', 'fingerprint')),
    direction TEXT NOT NULL CHECK(direction IN ('in', 'out')),
    value TEXT NOT NULL,
    PRIMARY KEY (request_id, kind, direction, value)
)`,
				`CREATE INDEX request_record_cursors_value_idx ON request_record_cursors (value, kind)`,
				`ALTER TABLE request_records ADD COLUMN turn_index INTEGER CHECK(turn_index IS NULL OR turn_index >= 1)`,
				`ALTER TABLE request_records ADD COLUMN session_link_json TEXT`,
			},
		},
		{
			Version: 23,
			Name:    "conversation_turn_state",
			// Turns are placed relative to the record a request links to
			// (ADR 0015): a new turn starts when the history holds more user
			// messages than that record's, or the newest user text changed.
			// Both comparison values are stored per record. Rows written
			// before this version keep NULLs; a request linking to one starts
			// its count again at turn 1.
			Statements: []string{
				`ALTER TABLE request_records ADD COLUMN turn_user_messages INTEGER CHECK(turn_user_messages IS NULL OR turn_user_messages >= 0)`,
				`ALTER TABLE request_records ADD COLUMN turn_user_fingerprint TEXT`,
			},
		},
		{
			Version: 24,
			Name:    "request_reasoning_effort",
			Statements: []string{
				`ALTER TABLE request_records ADD COLUMN reasoning_effort TEXT CHECK(reasoning_effort IS NULL OR length(reasoning_effort) BETWEEN 1 AND 32)`,
			},
		},
		{
			Version: 25,
			Name:    "routing_failure_policies",
			Statements: []string{
				`CREATE TABLE routing_settings (id INTEGER PRIMARY KEY CHECK(id = 1), document_json TEXT NOT NULL)`,
				`INSERT INTO routing_settings VALUES (1, '{"default_failure_policy":{"max_retries":1,"initial_delay_ms":500,"max_delay_ms":5000,"network_error":"retry_and_failover","response_timeout":"retry_and_failover","http_status":{"408":"retry_and_failover","429":"retry_and_failover","500":"retry_and_failover","502":"retry_and_failover","503":"retry_and_failover","504":"retry_and_failover","529":"retry_and_failover","401":"failover","403":"failover"}},"allow_unmatched_failover":true,"strategy":"retry_first","max_attempts":6}')`,
				`ALTER TABLE request_records ADD COLUMN recovery_json TEXT`,
				`CREATE TABLE response_affinities (
    principal TEXT NOT NULL, response_id TEXT NOT NULL, service_id TEXT NOT NULL,
    upstream_model TEXT NOT NULL, upstream_protocol TEXT NOT NULL, plan_type TEXT NOT NULL,
    created_at TEXT NOT NULL, PRIMARY KEY (principal, response_id)
)`,
			},
		},
		{Version: 26, Name: "reusable_recovery_paths", Statements: []string{
			`CREATE TABLE recovery_paths (id TEXT PRIMARY KEY, document_json TEXT NOT NULL)`,
		}},
		{Version: 27, Name: "service_priority_order", Statements: []string{
			`ALTER TABLE services ADD COLUMN sort_position INTEGER NOT NULL DEFAULT 0`,
			`WITH positions AS (SELECT id, ROW_NUMBER() OVER (ORDER BY id) - 1 AS position FROM services) UPDATE services SET sort_position = (SELECT position FROM positions WHERE positions.id = services.id)`,
			`CREATE INDEX services_order_idx ON services(sort_position, id)`,
			`UPDATE routing_settings SET document_json = json_set(document_json, '$.strategy', 'failover_only')`,
		}},
		{Version: 28, Name: "request_query_indexes", Statements: []string{
			`CREATE INDEX request_records_root_started_idx ON request_records(parent_request_id, started_at DESC, id DESC)`,
			`CREATE INDEX request_records_session_turns_idx ON request_records(COALESCE(session_id, id), started_at, id) WHERE parent_request_id IS NULL`,
			`CREATE INDEX request_records_previous_response_idx ON request_records(previous_response_id)`,
			`CREATE INDEX response_affinities_created_idx ON response_affinities(created_at)`,
		}},
		{Version: 29, Name: "official_price_ledger", Statements: []string{
			`CREATE TABLE pricing_versions (version TEXT PRIMARY KEY, activated_at TEXT NOT NULL, document_json TEXT NOT NULL)`,
			`CREATE INDEX pricing_versions_time_idx ON pricing_versions(activated_at)`,
			`CREATE TABLE pricing_rates (version TEXT NOT NULL, provider TEXT NOT NULL, model TEXT NOT NULL, document_json TEXT NOT NULL, PRIMARY KEY(version, provider, model))`,
			`CREATE TABLE pricing_configs (service_id TEXT PRIMARY KEY, document_json TEXT NOT NULL)`,
			`CREATE TABLE billing_ledger (root_id TEXT NOT NULL, attempt INTEGER NOT NULL, service_id TEXT NOT NULL, account_key TEXT NOT NULL, model TEXT NOT NULL, started_at TEXT NOT NULL, terminal INTEGER NOT NULL DEFAULT 0, usage_json TEXT, price_json TEXT, price_version TEXT NOT NULL DEFAULT '', amount_usd TEXT NOT NULL DEFAULT '0', tier TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT 'pending', revalued INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(root_id, attempt))`,
			`CREATE INDEX billing_ledger_service_time_idx ON billing_ledger(service_id, account_key, started_at)`,
			`CREATE INDEX billing_ledger_time_idx ON billing_ledger(started_at)`,
			`CREATE TABLE billing_periods (id TEXT PRIMARY KEY, service_id TEXT NOT NULL, account_key TEXT NOT NULL, kind TEXT NOT NULL, start_at TEXT NOT NULL, end_at TEXT NOT NULL, first_observed_at TEXT NOT NULL, observed_at TEXT NOT NULL, used_percent REAL NOT NULL, closed INTEGER NOT NULL DEFAULT 0)`,
			`CREATE INDEX billing_periods_service_idx ON billing_periods(service_id, account_key, end_at DESC)`,
			`CREATE TABLE billing_resets (service_id TEXT NOT NULL, account_key TEXT NOT NULL, reset_at TEXT NOT NULL, PRIMARY KEY(service_id, account_key, reset_at))`,
			`CREATE TABLE billing_metadata (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
			`INSERT INTO billing_metadata VALUES ('recording_since', strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'))`,
		}},
		{Version: 30, Name: "session_channel_bindings", Statements: []string{
			`CREATE TABLE channel_bindings (
 session_id TEXT NOT NULL, principal TEXT NOT NULL, protocol TEXT NOT NULL, model TEXT NOT NULL,
 service_id TEXT NOT NULL, source TEXT NOT NULL, request_id TEXT NOT NULL,
 updated_at TEXT NOT NULL, expires_at TEXT NOT NULL, request_started_at TEXT NOT NULL,
 PRIMARY KEY(session_id, principal, protocol, model))`,
			`CREATE INDEX channel_bindings_expiry_idx ON channel_bindings(expires_at)`,
			`CREATE TABLE channel_binding_releases (session_id TEXT PRIMARY KEY, released_at TEXT NOT NULL)`,
			`CREATE TABLE channel_binding_events (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, document_json TEXT NOT NULL)`,
			`CREATE INDEX channel_binding_events_session_idx ON channel_binding_events(session_id, id DESC)`,
		}},
		{Version: 31, Name: "request_first_token_timing", Statements: []string{
			`ALTER TABLE request_records ADD COLUMN first_token_ms INTEGER CHECK(first_token_ms IS NULL OR first_token_ms >= 0)`,
		}},
		{Version: 32, Name: "service_proxy_credentials", Statements: []string{
			`CREATE TABLE service_proxy_credentials (service_id TEXT PRIMARY KEY REFERENCES services(id) ON DELETE CASCADE, credential_value BLOB NOT NULL)`,
		}},
		{Version: 33, Name: "access_token_usage_indexes", Statements: []string{
			`ALTER TABLE billing_ledger ADD COLUMN local_access_token_id TEXT`,
			`CREATE INDEX request_records_root_token_time_idx ON request_records(local_access_token_id, started_at DESC, id DESC) WHERE parent_request_id IS NULL`,
		}},
		{Version: 34, Name: "privacy_tool_declaration_defaults", Statements: []string{
			`UPDATE policies
SET document_json = json_insert(
    document_json,
    '$.skip_tool_declarations', json('false'),
    '$.inspect_additional_tools', json('false')
)
WHERE id = 'policy_privacy_default'
  AND (json_type(document_json, '$.skip_tool_declarations') IS NULL
       OR json_type(document_json, '$.inspect_additional_tools') IS NULL)`,
		}},
		{Version: 35, Name: "request_model_redirect", Statements: []string{
			`ALTER TABLE request_records ADD COLUMN model_redirect_json TEXT`,
		}},
		{Version: 36, Name: "subscription_risk_events", Statements: []string{
			`CREATE TABLE subscription_risk_events (id INTEGER PRIMARY KEY AUTOINCREMENT, service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE, observed_at TEXT NOT NULL, document_json TEXT NOT NULL)`,
			`CREATE INDEX subscription_risk_events_service_idx ON subscription_risk_events(service_id, id DESC)`,
		}},
		{Version: 37, Name: "request_routing_decision", Statements: []string{
			`ALTER TABLE request_records ADD COLUMN routing_decision_json TEXT`,
		}},
		{Version: 38, Name: "request_client_type", Statements: []string{
			`ALTER TABLE request_records ADD COLUMN client_type TEXT`,
		}},
		{Version: 39, Name: "builtin_tool_credentials", Statements: []string{
			`CREATE TABLE builtin_tool_credentials (kind TEXT PRIMARY KEY, credential_value BLOB NOT NULL)`,
		}},
		{Version: 40, Name: "learned_client_identity", Statements: []string{
			`CREATE TABLE learned_client_identity (provider TEXT PRIMARY KEY, document_json TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		}},
		{Version: 41, Name: "shared_audit_payloads", Statements: []string{
			`CREATE TABLE audit_payloads (
    id INTEGER PRIMARY KEY,
    request_id TEXT NOT NULL REFERENCES request_records(id) ON DELETE CASCADE,
    content_key BLOB NOT NULL CHECK(length(content_key) = 32),
    nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    UNIQUE(request_id, content_key)
)`,
			// Keep legacy ciphertext readable until the bounded retention sweep
			// moves it into shared payloads. New rows contain only a reference.
			`ALTER TABLE audit_blobs ADD COLUMN payload_id INTEGER REFERENCES audit_payloads(id)
CHECK(payload_id IS NULL OR (length(nonce) = 0 AND length(ciphertext) = 0))`,
			`CREATE INDEX audit_blobs_payload_idx ON audit_blobs(payload_id)`,
			`CREATE TRIGGER audit_blob_payload_delete AFTER DELETE ON audit_blobs
WHEN OLD.payload_id IS NOT NULL BEGIN
    DELETE FROM audit_payloads WHERE id = OLD.payload_id
      AND NOT EXISTS (SELECT 1 FROM audit_blobs WHERE payload_id = OLD.payload_id);
END`,
			`CREATE TRIGGER audit_blob_payload_update AFTER UPDATE OF payload_id ON audit_blobs
WHEN OLD.payload_id IS NOT NULL AND OLD.payload_id IS NOT NEW.payload_id BEGIN
    DELETE FROM audit_payloads WHERE id = OLD.payload_id
      AND NOT EXISTS (SELECT 1 FROM audit_blobs WHERE payload_id = OLD.payload_id);
END`,
		}},
		{Version: 42, Name: "audit_exposure", Statements: []string{
			// pending must be in the CHECK from the start: SQLite cannot alter a
			// CHECK constraint without rebuilding the table.
			`ALTER TABLE audit_blobs ADD COLUMN exposure TEXT NOT NULL DEFAULT 'raw'
CHECK(exposure IN ('pending', 'shareable', 'raw'))`,
			// Upstream parts already left the machine and meta is redacted before
			// storage. Historical client-side parts stay raw: their privacy
			// decision survives only as event summary text.
			`UPDATE audit_blobs SET exposure = 'shareable'
WHERE direction IN ('upstream_request', 'upstream_response', 'http_meta', 'upstream_http_meta')`,
			`ALTER TABLE request_records ADD COLUMN privacy_decision TEXT`,
			`ALTER TABLE request_records ADD COLUMN privacy_findings_json TEXT`,
			`ALTER TABLE audit_settings ADD COLUMN agent_raw_access_enabled INTEGER NOT NULL DEFAULT 1
CHECK(agent_raw_access_enabled IN (0, 1))`,
		}},
		{Version: 43, Name: "key_envelopes", Statements: []string{
			// Data keys wrapped under the local key. An envelope that no longer
			// opens is renamed to '<kind>.orphaned.<timestamp>' and kept for
			// recovery.
			`CREATE TABLE key_envelopes (
    kind TEXT PRIMARY KEY,
    nonce BLOB NOT NULL CHECK(length(nonce) = 12),
    wrapped BLOB NOT NULL,
    created_at TEXT NOT NULL
)`,
		}},
		{Version: 44, Name: "raw_sealing", Statements: []string{
			// The public half of the raw sealing key. The store keeps one row;
			// pk_mac is HMAC(dek_audit) over it, so a swapped key is noticed.
			`CREATE TABLE raw_sealing_keys (
    id INTEGER PRIMARY KEY,
    public_key BLOB NOT NULL CHECK(length(public_key) = 32),
    pk_mac BLOB NOT NULL CHECK(length(pk_mac) = 32),
    created_at TEXT NOT NULL
)`,
			// The private half, wrapped under the raw password; kdf_json and
			// salt describe the derivation.
			`CREATE TABLE raw_key_envelopes (
    key_id INTEGER NOT NULL REFERENCES raw_sealing_keys(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK(kind IN ('password')),
    kdf_json TEXT NOT NULL,
    salt BLOB NOT NULL CHECK(length(salt) = 16),
    nonce BLOB NOT NULL CHECK(length(nonce) = 12),
    wrapped BLOB NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY(key_id, kind)
)`,
			// raw_v1 payloads are sealed with their own part key, which is
			// wrapped to the raw sealing public key (80 bytes of HPKE output).
			`ALTER TABLE audit_payloads ADD COLUMN sealing TEXT NOT NULL DEFAULT 'audit'
CHECK(sealing IN ('audit', 'raw_v1'))`,
			`ALTER TABLE audit_payloads ADD COLUMN key_id INTEGER REFERENCES raw_sealing_keys(id)`,
			`ALTER TABLE audit_payloads ADD COLUMN wrapped_key BLOB
CHECK((sealing = 'audit' AND key_id IS NULL AND wrapped_key IS NULL)
   OR (sealing = 'raw_v1' AND key_id IS NOT NULL AND wrapped_key IS NOT NULL AND length(wrapped_key) = 80))`,
			`CREATE INDEX audit_payloads_raw_key_idx ON audit_payloads(key_id) WHERE key_id IS NOT NULL`,
		}},
		{Version: 45, Name: "sealed_secrets", Statements: []string{
			// Secret values are sealed under dek_secrets as version ‖ nonce ‖
			// ciphertext ‖ tag, 29 bytes more than the plaintext. Rows copied
			// from a test build keep sealed = 0 until the store seals them
			// after migrating; every write sets sealed = 1.
			// Nothing references either rebuilt table.
			`CREATE TABLE service_credentials_new (
    service_id TEXT PRIMARY KEY REFERENCES services(id) ON DELETE CASCADE,
    credential_value BLOB NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    sealed INTEGER NOT NULL DEFAULT 0 CHECK(sealed IN (0, 1)),
    CHECK((sealed = 0 AND length(credential_value) BETWEEN 1 AND 16384)
       OR (sealed = 1 AND length(credential_value) BETWEEN 30 AND 16413))
)`,
			`INSERT INTO service_credentials_new (service_id, credential_value, created_at, updated_at)
SELECT service_id, credential_value, created_at, updated_at FROM service_credentials`,
			`DROP TABLE service_credentials`,
			`ALTER TABLE service_credentials_new RENAME TO service_credentials`,
			`CREATE TABLE local_access_token_secrets_new (
    token_id TEXT PRIMARY KEY REFERENCES local_access_tokens(id) ON DELETE CASCADE,
    token_value BLOB NOT NULL,
    sealed INTEGER NOT NULL DEFAULT 0 CHECK(sealed IN (0, 1)),
    CHECK((sealed = 0 AND length(token_value) = 48) OR (sealed = 1 AND length(token_value) = 77))
)`,
			`INSERT INTO local_access_token_secrets_new (token_id, token_value)
SELECT token_id, token_value FROM local_access_token_secrets`,
			`DROP TABLE local_access_token_secrets`,
			`ALTER TABLE local_access_token_secrets_new RENAME TO local_access_token_secrets`,
			`ALTER TABLE builtin_tool_credentials ADD COLUMN sealed INTEGER NOT NULL DEFAULT 0
CHECK(sealed IN (0, 1) AND (sealed = 0 OR length(credential_value) >= 30))`,
			`ALTER TABLE service_proxy_credentials ADD COLUMN sealed INTEGER NOT NULL DEFAULT 0
CHECK(sealed IN (0, 1) AND (sealed = 0 OR length(credential_value) >= 30))`,
			// OAuth tokens move here from the OS keystore (§5.9). They are
			// always sealed, so the table has no plaintext form.
			`CREATE TABLE subscription_credentials (
    service_id TEXT PRIMARY KEY REFERENCES services(id) ON DELETE CASCADE,
    credential_value BLOB NOT NULL CHECK(length(credential_value) >= 30),
    updated_at TEXT NOT NULL
)`,
		}},
		// Removed before release; the version stays so databases that ran it still open.
		{Version: 46, Name: "raw_passkey_envelopes"},
		{Version: 47, Name: "request_conversion_diagnostics", Statements: []string{
			`ALTER TABLE request_records ADD COLUMN conversion_diagnostics_json TEXT`,
		}},
		{Version: 48, Name: "request_first_answer_timing", Statements: []string{
			`ALTER TABLE request_records ADD COLUMN first_answer_ms INTEGER CHECK(first_answer_ms IS NULL OR first_answer_ms >= 0)`,
		}},
		// phone, payment_card, and account now only accept token placeholders.
		// Any save wrote the full kind list, so a stored natural style for them
		// would otherwise fail validation and take privacy protection down.
		//
		// Agents resend their history on every call, so request bodies are
		// stored as chunks shared within a session: audit_part_chunks orders a
		// part's chunks, and a chunk goes once nothing references it. Leaving
		// the chunked layout drops the references. The request capture limit
		// moves from 1 MiB to 32 MiB where it was never changed.
		{Version: 49, Name: "privacy_token_kinds_audit_chunks", Statements: []string{
			`UPDATE policies
SET document_json = json_set(
    document_json,
    '$.kind_rules',
    json((
        SELECT json_group_array(
            json(
                CASE
                    WHEN json_extract(value, '$.kind') IN ('phone', 'payment_card', 'account')
                        THEN json_set(value, '$.style', 'token')
                    ELSE value
                END
            )
        )
        FROM json_each(policies.document_json, '$.kind_rules')
    ))
)
WHERE id = 'policy_privacy_default'
  AND json_type(document_json, '$.kind_rules') = 'array'
  AND EXISTS (
      SELECT 1 FROM json_each(policies.document_json, '$.kind_rules')
      WHERE json_extract(value, '$.kind') IN ('phone', 'payment_card', 'account')
        AND json_extract(value, '$.style') IS NOT 'token'
  )`,
			`CREATE TABLE audit_chunks (
    id INTEGER PRIMARY KEY,
    scope TEXT NOT NULL,
    content_key BLOB NOT NULL CHECK(length(content_key) = 32),
    nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    UNIQUE(scope, content_key)
)`,
			`CREATE TABLE audit_part_chunks (
    request_id TEXT NOT NULL,
    direction TEXT NOT NULL,
    seq INTEGER NOT NULL CHECK(seq >= 0),
    chunk_id INTEGER NOT NULL REFERENCES audit_chunks(id),
    PRIMARY KEY (request_id, direction, seq),
    FOREIGN KEY (request_id, direction) REFERENCES audit_blobs(request_id, direction) ON DELETE CASCADE
)`,
			`CREATE INDEX audit_part_chunks_chunk_idx ON audit_part_chunks(chunk_id)`,
			`CREATE TRIGGER audit_part_chunk_delete AFTER DELETE ON audit_part_chunks BEGIN
    DELETE FROM audit_chunks WHERE id = OLD.chunk_id
      AND NOT EXISTS (SELECT 1 FROM audit_part_chunks WHERE chunk_id = OLD.chunk_id);
END`,
			// SQLite verifies a CHECK on an added column against every existing
			// row, reading each row's overflow pages. With gigabytes of inline
			// captures from before shared payloads, that outlasted the desktop's
			// ready timeout, so triggers enforce the layouts instead. Databases
			// that applied the first form of this migration have a column CHECK
			// in place of these triggers.
			`ALTER TABLE audit_blobs ADD COLUMN layout TEXT NOT NULL DEFAULT 'whole'`,
			`CREATE TRIGGER audit_blob_layout_check_insert BEFORE INSERT ON audit_blobs
WHEN NEW.layout NOT IN ('whole', 'chunks', 'recipe') BEGIN
    SELECT RAISE(ABORT, 'audit_blobs.layout must be whole, chunks, or recipe');
END`,
			`CREATE TRIGGER audit_blob_layout_check_update BEFORE UPDATE OF layout ON audit_blobs
WHEN NEW.layout NOT IN ('whole', 'chunks', 'recipe') BEGIN
    SELECT RAISE(ABORT, 'audit_blobs.layout must be whole, chunks, or recipe');
END`,
			`CREATE TRIGGER audit_blob_layout_whole AFTER UPDATE OF layout ON audit_blobs
WHEN NEW.layout = 'whole' AND OLD.layout <> 'whole' BEGIN
    DELETE FROM audit_part_chunks WHERE request_id = NEW.request_id AND direction = NEW.direction;
END`,
			`UPDATE audit_settings SET request_body_max_bytes = 33554432 WHERE request_body_max_bytes = 1048576`,
		}},
		// Configuration sync keeps a change log so a save can schedule a sync,
		// and one row of settings and status. Both are gateway-owned: the log is
		// never uploaded, and sync_state.config_json is stripped before a
		// package leaves the device, so a remote cannot see where it is stored.
		//
		// Only the low-frequency configuration tables get triggers. Requests,
		// audit blobs, the billing ledger, channel bindings, and learned
		// identities are written per request or per observation and are not
		// synced, so they must not schedule a sync.
		//
		// routing_settings and audit_settings deliberately have no trigger:
		// neither document leaves the device. The parts of routing_settings
		// that name a service travel inside the service records themselves,
		// and audit exposure stays each device's own decision. For the same
		// reason a service's subscription row gets no credential trigger: a
		// subscription login is performed on each device rather than copied,
		// so its OAuth token never enters a package.
		{Version: 50, Name: "config_sync", Statements: []string{
			`CREATE TABLE config_change_log (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    entity_kind TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    changed_at TEXT NOT NULL
)`,
			`CREATE INDEX config_change_log_changed_idx ON config_change_log(changed_at)`,
			`CREATE TRIGGER config_change_services AFTER INSERT ON services BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service', NEW.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_services_update AFTER UPDATE ON services BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service', NEW.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_services_delete AFTER DELETE ON services BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service', OLD.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_service_credentials AFTER INSERT ON service_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service_credential', NEW.service_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_service_credentials_update AFTER UPDATE ON service_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service_credential', NEW.service_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_service_credentials_delete AFTER DELETE ON service_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service_credential', OLD.service_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_service_proxy_credentials AFTER INSERT ON service_proxy_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service_proxy_credential', NEW.service_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_service_proxy_credentials_update AFTER UPDATE ON service_proxy_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service_proxy_credential', NEW.service_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_service_proxy_credentials_delete AFTER DELETE ON service_proxy_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service_proxy_credential', OLD.service_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_builtin_tool_credentials AFTER INSERT ON builtin_tool_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('builtin_tool_credential', NEW.kind, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_builtin_tool_credentials_update AFTER UPDATE ON builtin_tool_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('builtin_tool_credential', NEW.kind, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_builtin_tool_credentials_delete AFTER DELETE ON builtin_tool_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('builtin_tool_credential', OLD.kind, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_policies AFTER INSERT ON policies BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('policy', NEW.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_policies_update AFTER UPDATE ON policies BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('policy', NEW.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_policies_delete AFTER DELETE ON policies BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('policy', OLD.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_privacy_model_installations AFTER INSERT ON privacy_model_installations BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('privacy_model', NEW.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_privacy_model_installations_update AFTER UPDATE ON privacy_model_installations BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('privacy_model', NEW.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_privacy_model_installations_delete AFTER DELETE ON privacy_model_installations BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('privacy_model', OLD.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_pricing_configs AFTER INSERT ON pricing_configs BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('pricing_config', NEW.service_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_pricing_configs_update AFTER UPDATE ON pricing_configs BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('pricing_config', NEW.service_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_pricing_configs_delete AFTER DELETE ON pricing_configs BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('pricing_config', OLD.service_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			// One row of settings and status. config_json holds the user's sync
			// options and the remote location, including its credentials; the
			// engine strips those fields before sealing a package, so the remote
			// never learns where it lives. The destination itself is pinned by
			// the confirmed remote_identity: a package response that claims a
			// different store is refused, so remote_etag alone is not trusted.
			`CREATE TABLE sync_state (
    id INTEGER PRIMARY KEY CHECK(id = 1),
    device_id TEXT NOT NULL,
    config_json TEXT NOT NULL,
    passphrase_state TEXT NOT NULL DEFAULT 'unset' CHECK(passphrase_state IN ('unset', 'set')),
    key_salt BLOB,
    key_params_json TEXT,
    remote_identity TEXT,
    remote_etag TEXT,
    remote_revision INTEGER NOT NULL DEFAULT 0,
    last_synced_at TEXT,
    last_error TEXT,
    retained_through TEXT,
    CHECK ((passphrase_state = 'unset' AND key_salt IS NULL AND key_params_json IS NULL)
        OR (passphrase_state = 'set' AND key_salt IS NOT NULL AND key_params_json IS NOT NULL))
)`,
			// The cached sync key, sealed under dek_secrets with the row key as
			// additional data. It fits the secret-column shape, so the plaintext
			// sweep and the unreadable-secret count cover it too.
			`CREATE TABLE sync_key_material (
    key TEXT PRIMARY KEY,
    credential_value BLOB NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    sealed INTEGER NOT NULL DEFAULT 1 CHECK(sealed IN (0, 1))
)`,
			// A deleted entity stays here so a device that still has it deletes
			// rather than resurrects it. Tombstones are kept for ninety days.
			`CREATE TABLE sync_tombstone (
    entity_kind TEXT NOT NULL,
    sync_id TEXT NOT NULL,
    deleted_at TEXT NOT NULL,
    PRIMARY KEY (entity_kind, sync_id)
)`,
			// The last package this device synced, sealed under dek_secrets. It
			// is the merge base: without it a two-device edit cannot tell which
			// side changed, and every difference looks like a conflict.
			`CREATE TABLE sync_baseline (
    key TEXT PRIMARY KEY,
    payload_blob BLOB NOT NULL,
    revision INTEGER NOT NULL,
    updated_at TEXT NOT NULL,
    sealed INTEGER NOT NULL DEFAULT 1 CHECK(sealed IN (0, 1))
)`,
		}},
		{Version: 51, Name: "request_privacy_ignored", Statements: []string{
			`ALTER TABLE request_records ADD COLUMN privacy_ignored_json TEXT`,
		}},
		{Version: 52, Name: "privacy_stand_ins", Statements: []string{
			// The IPv4 stand-ins each conversation issued, so a restart does
			// not rename one its history quotes. owner is a keyed fingerprint
			// of the value, never the value.
			`CREATE TABLE privacy_stand_ins (
    session_id TEXT NOT NULL,
    stand_in TEXT NOT NULL,
    owner TEXT NOT NULL,
    issued_at TEXT NOT NULL,
    PRIMARY KEY (session_id, stand_in)
)`,
		}},
		{Version: 53, Name: "session_cursor_lookup_order", Statements: []string{
			// Keep the ordering and principal beside each cursor so a repeated
			// conversation id can seek its newest matching root without sorting
			// every request ever sent in that conversation.
			`ALTER TABLE request_record_cursors ADD COLUMN started_at TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE request_record_cursors ADD COLUMN local_access_token_id TEXT`,
			`UPDATE request_record_cursors SET (started_at, local_access_token_id) = (
    SELECT started_at, local_access_token_id FROM request_records WHERE id = request_id
)`,
			`CREATE INDEX request_record_cursors_latest_idx ON request_record_cursors
    (value, kind, direction, started_at DESC, request_id DESC)`,
			`CREATE INDEX request_record_cursors_principal_latest_idx ON request_record_cursors
    (value, kind, direction, local_access_token_id, started_at DESC, request_id DESC)`,
			`DROP INDEX request_record_cursors_value_idx`,
			`CREATE INDEX request_records_output_latest_idx ON request_records
    (output_response_id, started_at DESC, id DESC)
    WHERE parent_request_id IS NULL AND session_id IS NOT NULL`,
			`CREATE INDEX request_records_previous_latest_idx ON request_records
    (previous_response_id, started_at DESC, id DESC)
    WHERE parent_request_id IS NULL AND session_id IS NOT NULL`,
			`CREATE INDEX request_records_output_principal_latest_idx ON request_records
    (output_response_id, local_access_token_id, started_at DESC, id DESC)
    WHERE parent_request_id IS NULL AND session_id IS NOT NULL`,
			`CREATE INDEX request_records_previous_principal_latest_idx ON request_records
    (previous_response_id, local_access_token_id, started_at DESC, id DESC)
    WHERE parent_request_id IS NULL AND session_id IS NOT NULL`,
			`DROP INDEX request_records_output_response_id_idx`,
			`DROP INDEX request_records_previous_response_idx`,
			// Store writes provide these fields directly; old SQL writers that
			// omit them still get valid ordering. Changes to the parent record
			// cannot leave the derived fields stale.
			`CREATE TRIGGER request_cursor_fill_order AFTER INSERT ON request_record_cursors
WHEN NEW.started_at = '' BEGIN
    UPDATE request_record_cursors SET (started_at, local_access_token_id) = (
        SELECT started_at, local_access_token_id FROM request_records WHERE id = NEW.request_id
    ) WHERE request_id = NEW.request_id AND kind = NEW.kind AND direction = NEW.direction AND value = NEW.value;
END`,
			`CREATE TRIGGER request_cursor_update_order AFTER UPDATE OF started_at, local_access_token_id ON request_records
WHEN OLD.started_at IS NOT NEW.started_at OR OLD.local_access_token_id IS NOT NEW.local_access_token_id BEGIN
    UPDATE request_record_cursors SET started_at = NEW.started_at, local_access_token_id = NEW.local_access_token_id
    WHERE request_id = NEW.id;
END`,
		}},
		{Version: 54, Name: "access_token_sync", Statements: []string{
			// A completed run may consume only the force push it started with.
			`ALTER TABLE sync_state ADD COLUMN force_push_generation INTEGER NOT NULL DEFAULT 0`,
			// An access token is configuration a package carries, so issuing,
			// changing, or removing one has to reach the change log the sync
			// schedule reads. Its value lives in its own table, which is written
			// with the row that names it and therefore needs no trigger of its
			// own.
			//
			// The bootstrap token is a token like any other here: it is stored
			// as one the user holds, and a device that has just been installed
			// therefore has one change waiting — the token it issued itself.
			`CREATE TRIGGER config_change_access_tokens AFTER INSERT ON local_access_tokens BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('access_token', NEW.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_access_tokens_update AFTER UPDATE ON local_access_tokens BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('access_token', NEW.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_access_tokens_delete AFTER DELETE ON local_access_tokens BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('access_token', OLD.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
		}},
		{Version: 55, Name: "request_output_activity", Statements: []string{
			// What a call's response is producing, refreshed while it streams,
			// so the request list can show what a conversation is doing.
			`ALTER TABLE request_records ADD COLUMN output_json TEXT`,
		}},
		// What a fresh install starts with.
		//
		// The bootstrap token was stored as one a user created, so a fresh
		// install's lone token looked like a configured one. It is the token
		// issued in the same instant the bootstrap completed. The change is
		// logged, so a sync carries the corrected source to other devices.
		//
		// Privacy protection is on, with the regex detector replacing
		// credentials only, and the allowlist gains the domains reserved for
		// examples and tests. A policy nobody saved moves to that default: it has
		// no kind_rules, which every save writes, and still holds what the
		// earlier migrations seeded. Any other policy without kind_rules was
		// saved by a test build before they existed; it keeps the per-kind rules
		// it was read with until now, so the new code defaults leave it alone.
		//
		// Neither policy rewrite is a change the user made, so the change log
		// trigger is held off around them and updated_at is left as it was. A
		// configuration sync then treats the new default like a seeded row, and
		// an edit made on another device still wins over it.
		//
		// The raw key gains a second envelope kind, opened by a key the desktop
		// keeps behind Touch ID. SQLite cannot widen a CHECK in place, so the
		// envelope table is rebuilt; nothing references it. Envelopes of kinds
		// that test builds before v0.1.0 wrote, which no build reads now, are
		// left out: the new table rejects them.
		//
		// A subagent's conversation records the conversation that started it,
		// so the request list can show it under its parent. Only subagent calls
		// carry the link, so the index leaves out every other call.
		{Version: 56, Name: "install_defaults_biometric_subagent_links", Statements: []string{
			`UPDATE local_access_tokens SET source = 'system_default'
WHERE source = 'user'
  AND created_at = (SELECT completed_at FROM local_access_token_bootstrap_state WHERE singleton = 1)`,
			`DROP TRIGGER config_change_policies_update`,
			`UPDATE policies
SET document_json = json_set(
    document_json,
    '$.enabled', json('true'),
    '$.allowlist_rules', json('[
        {"type":"domain_suffix","value":"localhost"},
        {"type":"domain_suffix","value":"github.com"},
        {"type":"domain_suffix","value":"githubusercontent.com"},
        {"type":"domain_suffix","value":"example.com"},
        {"type":"domain_suffix","value":"example.net"},
        {"type":"domain_suffix","value":"example.org"},
        {"type":"domain_suffix","value":"example"},
        {"type":"domain_suffix","value":"test"},
        {"type":"domain_suffix","value":"invalid"},
        {"type":"cidr","value":"127.0.0.0/8"},
        {"type":"cidr","value":"::1/128"},
        {"type":"cidr","value":"10.0.0.0/8"},
        {"type":"cidr","value":"172.16.0.0/12"},
        {"type":"cidr","value":"192.168.0.0/16"},
        {"type":"cidr","value":"169.254.0.0/16"}
    ]'),
    '$.kind_rules', json('[
        {"kind":"common_secret","enabled":true,"style":"token","notify":true},
        {"kind":"payment_card","enabled":false,"style":"token","notify":true},
        {"kind":"account","enabled":false,"style":"token","notify":true},
        {"kind":"email","enabled":false,"style":"natural","notify":true},
        {"kind":"phone","enabled":false,"style":"token","notify":true},
        {"kind":"url","enabled":false,"style":"natural","notify":true},
        {"kind":"ip_address","enabled":false,"style":"natural","notify":true},
        {"kind":"private_person","enabled":false,"style":"token","notify":true},
        {"kind":"private_address","enabled":false,"style":"token","notify":true},
        {"kind":"private_date","enabled":false,"style":"token","notify":true}
    ]')
)
WHERE id = 'policy_privacy_default'
  AND json_type(document_json, '$.kind_rules') IS NULL
  AND json_type(document_json, '$.enabled') = 'false'
  AND json_extract(document_json, '$.detector') = 'regex'
  AND json_type(document_json, '$.local_model_id') = 'null'
  AND json_extract(document_json, '$.min_confidence') = 0.8
  AND json_extract(document_json, '$.regex_source') = 'builtin'
  AND json_extract(document_json, '$.custom_regex_rules') = '[]'
  AND json_extract(document_json, '$.allowlist_rules') = json('[
        {"type":"domain_suffix","value":"localhost"},
        {"type":"domain_suffix","value":"github.com"},
        {"type":"domain_suffix","value":"githubusercontent.com"},
        {"type":"cidr","value":"127.0.0.0/8"},
        {"type":"cidr","value":"::1/128"},
        {"type":"cidr","value":"10.0.0.0/8"},
        {"type":"cidr","value":"172.16.0.0/12"},
        {"type":"cidr","value":"192.168.0.0/16"},
        {"type":"cidr","value":"169.254.0.0/16"}
    ]')
  AND json_extract(document_json, '$.match') = '{}'
  AND json_extract(document_json, '$.request_action') = 'redact'
  AND json_extract(document_json, '$.response_action') = 'allow'
  AND json_type(document_json, '$.response_restore') = 'true'
  AND json_type(document_json, '$.restore_tool_arguments') = 'true'
  AND json_type(document_json, '$.placeholder_notice') = 'true'
  AND json_type(document_json, '$.skip_tool_declarations') = 'false'
  AND json_type(document_json, '$.inspect_additional_tools') = 'false'`,
			`UPDATE policies
SET document_json = json_set(
    document_json,
    '$.kind_rules', json('[
        {"kind":"common_secret","enabled":true,"style":"token","notify":true},
        {"kind":"payment_card","enabled":true,"style":"token","notify":true},
        {"kind":"account","enabled":true,"style":"token","notify":true},
        {"kind":"email","enabled":true,"style":"natural","notify":true},
        {"kind":"phone","enabled":true,"style":"token","notify":true},
        {"kind":"url","enabled":false,"style":"natural","notify":true},
        {"kind":"ip_address","enabled":false,"style":"natural","notify":true},
        {"kind":"private_person","enabled":true,"style":"token","notify":true},
        {"kind":"private_address","enabled":true,"style":"token","notify":true},
        {"kind":"private_date","enabled":false,"style":"token","notify":true}
    ]')
)
WHERE id = 'policy_privacy_default'
  AND json_type(document_json, '$.kind_rules') IS NULL`,
			`CREATE TRIGGER config_change_policies_update AFTER UPDATE ON policies BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('policy', NEW.id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TABLE raw_key_envelopes_new (
    key_id INTEGER NOT NULL REFERENCES raw_sealing_keys(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK(kind IN ('password', 'biometric')),
    kdf_json TEXT NOT NULL,
    salt BLOB NOT NULL CHECK(length(salt) = 16),
    nonce BLOB NOT NULL CHECK(length(nonce) = 12),
    wrapped BLOB NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY(key_id, kind)
)`,
			`INSERT INTO raw_key_envelopes_new (key_id, kind, kdf_json, salt, nonce, wrapped, created_at)
SELECT key_id, kind, kdf_json, salt, nonce, wrapped, created_at FROM raw_key_envelopes
WHERE kind IN ('password', 'biometric')`,
			`DROP TABLE raw_key_envelopes`,
			`ALTER TABLE raw_key_envelopes_new RENAME TO raw_key_envelopes`,
			`ALTER TABLE request_records ADD COLUMN parent_session_id TEXT`,
			`CREATE INDEX request_records_parent_session_idx ON request_records(parent_session_id) WHERE parent_session_id IS NOT NULL`,
		}},
		// What each call carried to the model, read from its request body. A
		// root call keeps its own facts in context_json: how its input splits
		// by source as the body estimates it, the digests of its system prompt
		// and tools, its marks, and the memory files its history shows written
		// and read and the skills it shows loaded. Retries repeat their root's
		// body and carry none.
		//
		// The project a call named, its client and the rules, memory, skills
		// and MCP tools it carried change rarely, so context_sets keeps each
		// such set once, keyed by the SHA-256 of its items, and calls point at
		// it. Their item versions and the calls that carried them first and
		// last come from the sets through request_records_context_set_idx. A
		// set goes with the last call that points at it.
		//
		// The first call to end with a set fills in what the set says beyond
		// its items, and marks it derived: the skills' descriptions and the MCP
		// tools' names go to context_catalogs, one row per content that sets
		// share, and the lines of a memory index the project's client had not
		// carried before go to memory_entries, one row per project, client and
		// file. An entry the index already listed when the client's calls
		// first carried it is preexisting; one a later index drops is removed.
		// A catalog goes with the last set that points at it, a client's
		// entries with its last set, and a removed entry once no call kept
		// started before it was removed.
		{Version: 57, Name: "request_context_memory", Statements: []string{
			`CREATE TABLE context_catalogs (
    id INTEGER PRIMARY KEY,
    catalog_key BLOB NOT NULL UNIQUE,
    catalog_json TEXT NOT NULL
)`,
			`CREATE TABLE context_sets (
    id INTEGER PRIMARY KEY,
    project TEXT NOT NULL,
    client_type TEXT NOT NULL,
    items_key BLOB NOT NULL,
    items_json TEXT NOT NULL,
    catalog_id INTEGER,
    derived INTEGER NOT NULL DEFAULT 0,
    UNIQUE (project, client_type, items_key)
)`,
			`CREATE INDEX context_sets_catalog_idx ON context_sets(catalog_id) WHERE catalog_id IS NOT NULL`,
			`CREATE TABLE memory_entries (
    project TEXT NOT NULL,
    client_type TEXT NOT NULL,
    file TEXT NOT NULL,
    title TEXT NOT NULL,
    hook TEXT NOT NULL,
    first_seen_at TEXT NOT NULL,
    first_request_id TEXT NOT NULL,
    preexisting INTEGER NOT NULL,
    removed_at TEXT,
    PRIMARY KEY (project, client_type, file)
) WITHOUT ROWID`,
			`ALTER TABLE request_records ADD COLUMN context_json TEXT`,
			`ALTER TABLE request_records ADD COLUMN context_set_id INTEGER`,
			`CREATE INDEX request_records_context_set_idx ON request_records(context_set_id, started_at)
WHERE context_set_id IS NOT NULL`,
			`CREATE INDEX request_records_context_activity_idx ON request_records(context_set_id, started_at)
WHERE ` + ContextActivityFilter,
			`CREATE TRIGGER request_context_set_delete AFTER DELETE ON request_records
WHEN OLD.context_set_id IS NOT NULL BEGIN
    DELETE FROM context_sets WHERE id = OLD.context_set_id
      AND NOT EXISTS (SELECT 1 FROM request_records WHERE context_set_id = OLD.context_set_id);
END`,
			`CREATE TRIGGER request_context_set_update AFTER UPDATE OF context_set_id ON request_records
WHEN OLD.context_set_id IS NOT NULL AND OLD.context_set_id IS NOT NEW.context_set_id BEGIN
    DELETE FROM context_sets WHERE id = OLD.context_set_id
      AND NOT EXISTS (SELECT 1 FROM request_records WHERE context_set_id = OLD.context_set_id);
END`,
			`CREATE TRIGGER context_set_derived_delete AFTER DELETE ON context_sets BEGIN
    DELETE FROM context_catalogs WHERE id = OLD.catalog_id
      AND NOT EXISTS (SELECT 1 FROM context_sets WHERE catalog_id = OLD.catalog_id);
    DELETE FROM memory_entries WHERE project = OLD.project AND client_type = OLD.client_type
      AND (NOT EXISTS (SELECT 1 FROM context_sets WHERE project = OLD.project AND client_type = OLD.client_type)
        OR removed_at <= (SELECT MIN((SELECT MIN(started_at) FROM request_records WHERE context_set_id = sets.id))
          FROM context_sets sets WHERE sets.project = OLD.project AND sets.client_type = OLD.client_type));
END`,
		}},
		// A token limited to selected API providers keeps the list here. The
		// update trigger on local_access_tokens already logs both columns for
		// sync. A provider deleted later stays listed and matches nothing, so
		// the token never widens to every provider.
		{Version: 58, Name: "access_token_service_scope", Statements: []string{
			`ALTER TABLE local_access_tokens ADD COLUMN service_scope TEXT NOT NULL DEFAULT 'all'
    CHECK(service_scope IN ('all', 'selected'))`,
			`ALTER TABLE local_access_tokens ADD COLUMN service_ids_json TEXT NOT NULL DEFAULT '[]'
    CHECK(json_valid(service_ids_json) AND json_type(service_ids_json) = 'array')`,
		}},
		// Request image compression adds up what it did to forwarded
		// requests in this one row. Deleting, purging or expiring request
		// records leaves it alone. since is when counting began: this
		// upgrade, or the install. Earlier requests are not counted.
		{Version: 59, Name: "image_compression_totals", Statements: []string{
			`CREATE TABLE image_compression_totals (
    id INTEGER PRIMARY KEY CHECK(id = 1),
    since TEXT NOT NULL,
    requests INTEGER NOT NULL DEFAULT 0 CHECK(requests >= 0),
    images INTEGER NOT NULL DEFAULT 0 CHECK(images >= 0),
    compressed INTEGER NOT NULL DEFAULT 0 CHECK(compressed >= 0),
    original_bytes INTEGER NOT NULL DEFAULT 0 CHECK(original_bytes >= 0),
    sent_bytes INTEGER NOT NULL DEFAULT 0 CHECK(sent_bytes >= 0)
)`,
			`INSERT INTO image_compression_totals (id, since) VALUES (1, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))`,
		}},
		{Version: 60, Name: "plugins_request_metadata_extension_points_and_tasks", Statements: []string{
			// An early test build of the plugins created plugin_settings and
			// plugin_credentials without recording a migration, and a
			// database it ran on still has them. No recorded migration
			// creates them before this one, so what is there is that
			// build's and goes before they are created again.
			`DROP TABLE IF EXISTS plugin_credentials`,
			`DROP TABLE IF EXISTS plugin_settings`,
			// The user's choices for each plugin. Plugins come from the
			// builtin set and the plugin directory; a row exists once the
			// user changed something, and a plugin without one is disabled.
			// excluded_clients_json lists the client types the plugin is off
			// for; workspace_binding binds a new session to the value its
			// workspace had; auto_refresh lets the host swap a session's
			// resident block when the plugin's data changed; lookup_enabled
			// lets the model run the plugin's queries through the lookup
			// outlet. hook_limits_json holds the user's time limits of the
			// plugin's extension points, in milliseconds by hook;
			// fail_closed the user's consent that a request its entry hook
			// cannot decide is refused; ui_enabled whether its interface
			// code loads.
			`CREATE TABLE plugin_settings (
    plugin_key TEXT PRIMARY KEY CHECK(length(plugin_key) BETWEEN 1 AND 32),
    enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0, 1)),
    granted_capabilities_json TEXT NOT NULL DEFAULT '[]',
    network_origins_json TEXT NOT NULL DEFAULT '[]',
    privacy_trusted INTEGER NOT NULL DEFAULT 0 CHECK(privacy_trusted IN (0, 1)),
    turn_wait_ms INTEGER NOT NULL DEFAULT 2500 CHECK(turn_wait_ms BETWEEN 1000 AND 5000),
    config_json TEXT NOT NULL DEFAULT '{}' CHECK(length(config_json) <= 65536),
    excluded_clients_json TEXT NOT NULL DEFAULT '[]' CHECK(length(excluded_clients_json) <= 4096),
    workspace_binding INTEGER NOT NULL DEFAULT 1 CHECK(workspace_binding IN (0, 1)),
    auto_refresh INTEGER NOT NULL DEFAULT 0 CHECK(auto_refresh IN (0, 1)),
    lookup_enabled INTEGER NOT NULL DEFAULT 1 CHECK(lookup_enabled IN (0, 1)),
    hook_limits_json TEXT NOT NULL DEFAULT '{}' CHECK(length(hook_limits_json) <= 4096),
    fail_closed INTEGER NOT NULL DEFAULT 0 CHECK(fail_closed IN (0, 1)),
    ui_enabled INTEGER NOT NULL DEFAULT 1 CHECK(ui_enabled IN (0, 1)),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
)`,
			// The settings of every plugin at once: the pause of them all,
			// the budget of what they inject into one request, and the
			// interface language what they inject follows. One row, absent
			// until the first change.
			`CREATE TABLE plugin_host_settings (
    id INTEGER PRIMARY KEY CHECK(id = 1),
    document_json TEXT NOT NULL CHECK(length(document_json) <= 4096),
    updated_at TEXT NOT NULL
)`,
			// A plugin's part in one session: the turn it first took part in,
			// which is where it may ask what the session lacks, and whether
			// the user paused it there. Only numbers, never conversation text.
			`CREATE TABLE plugin_sessions (
    plugin_key TEXT NOT NULL REFERENCES plugin_settings(plugin_key) ON DELETE CASCADE,
    session_id TEXT NOT NULL CHECK(length(session_id) BETWEEN 1 AND 256),
    first_turn INTEGER NOT NULL CHECK(first_turn >= 0),
    paused INTEGER NOT NULL DEFAULT 0 CHECK(paused IN (0, 1)),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (plugin_key, session_id)
)`,
			// Credential slots a plugin declares, sealed under dek_secrets like
			// builtin_tool_credentials. id is <plugin_key>/<name>, the key the
			// seal binds; origin is the one address the host injects it for.
			`CREATE TABLE plugin_credentials (
    id TEXT PRIMARY KEY CHECK(length(id) BETWEEN 3 AND 65),
    plugin_key TEXT NOT NULL REFERENCES plugin_settings(plugin_key) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 32),
    credential_value BLOB NOT NULL,
    sealed INTEGER NOT NULL DEFAULT 0 CHECK(sealed IN (0, 1) AND (sealed = 0 OR length(credential_value) >= 30)),
    origin TEXT NOT NULL CHECK(length(origin) BETWEEN 1 AND 512),
    hint TEXT NOT NULL DEFAULT '' CHECK(length(hint) <= 8),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (plugin_key, name)
)`,
			// astrlink.store: each plugin's own values, such as project to
			// scope mappings.
			`CREATE TABLE plugin_kv (
    plugin_key TEXT NOT NULL REFERENCES plugin_settings(plugin_key) ON DELETE CASCADE,
    key TEXT NOT NULL CHECK(length(key) BETWEEN 1 AND 256),
    value_json TEXT NOT NULL CHECK(length(value_json) <= 65536),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (plugin_key, key)
)`,
			// Request attributes: the user's own and those plugins register.
			// owner is user or the key of the plugin that registered it.
			`CREATE TABLE metadata_attributes (
    key TEXT PRIMARY KEY CHECK(length(key) BETWEEN 1 AND 32),
    label TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    pattern TEXT NOT NULL,
    marker TEXT UNIQUE,
    owner TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
)`,
			// Values kept for an access token (its default) or a session (its
			// binding). Values from request headers stay in request records.
			`CREATE TABLE metadata_values (
    target_kind TEXT NOT NULL CHECK(target_kind IN ('token', 'session')),
    target_id TEXT NOT NULL,
    key TEXT NOT NULL REFERENCES metadata_attributes(key) ON DELETE CASCADE,
    value TEXT NOT NULL,
    source TEXT NOT NULL CHECK(source IN ('token_default', 'model_marker', 'user_marker', 'user_answer', 'workspace', 'manual')),
    turn INTEGER,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (target_kind, target_id, key)
)`,
			// The value a workspace was bound to, for a new session there to
			// start with. workspace is a keyed fingerprint of the directory's
			// path and name its last element; the path itself is not kept.
			`CREATE TABLE metadata_workspace_values (
    key TEXT NOT NULL REFERENCES metadata_attributes(key) ON DELETE CASCADE,
    workspace TEXT NOT NULL CHECK(length(workspace) = 64),
    name TEXT NOT NULL CHECK(length(name) <= 256),
    value TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (key, workspace)
)`,
			`ALTER TABLE request_records ADD COLUMN metadata_json TEXT`,
			`ALTER TABLE request_records ADD COLUMN plugin_records_json TEXT`,
			// The tasks of task plugins, written for new-api's task plugin
			// API: one row per generation a client submitted. id is the
			// public id clients read it by; upstream_task_id the vendor's,
			// which stays in the gateway. owner is the access token that
			// submitted it, '' on a gateway without tokens, and only it reads
			// the task. surface is the protocol or native route it came by,
			// operation what it asked of it. data_json is the vendor's latest
			// snapshot, NULL once a route keeps no result; state_json the
			// plugin's own state between polls; usage_json the usage facts it
			// reported; request_json what the protocol answers echo.
			// result_url is the result the vendor named, or stored: for one
			// kept in the plugin task directory. next_poll_at is when the
			// poller asks next, NULL once the task ended.
			`CREATE TABLE plugin_tasks (
    id TEXT PRIMARY KEY CHECK(length(id) BETWEEN 8 AND 64),
    plugin_key TEXT NOT NULL CHECK(length(plugin_key) BETWEEN 1 AND 32),
    plugin_version TEXT NOT NULL,
    service_id TEXT NOT NULL,
    owner TEXT NOT NULL DEFAULT '',
    surface TEXT NOT NULL,
    operation TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL,
    upstream_model TEXT NOT NULL,
    upstream_task_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK(status IN ('NOT_START', 'SUBMITTED', 'QUEUED', 'IN_PROGRESS', 'SUCCESS', 'FAILURE', 'UNKNOWN')),
    progress TEXT NOT NULL DEFAULT '',
    fail_reason TEXT NOT NULL DEFAULT '',
    retain INTEGER NOT NULL DEFAULT 1 CHECK(retain IN (0, 1)),
    data_json TEXT CHECK(data_json IS NULL OR length(data_json) <= 4194304),
    state_json TEXT CHECK(state_json IS NULL OR length(state_json) <= 1048576),
    usage_json TEXT CHECK(usage_json IS NULL OR length(usage_json) <= 65536),
    request_json TEXT CHECK(request_json IS NULL OR length(request_json) <= 1048576),
    result_url TEXT NOT NULL DEFAULT '' CHECK(length(result_url) <= 65536),
    poll_failures INTEGER NOT NULL DEFAULT 0,
    request_id TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    finished_at TEXT,
    next_poll_at TEXT
)`,
			`CREATE INDEX plugin_tasks_due ON plugin_tasks(next_poll_at) WHERE next_poll_at IS NOT NULL`,
			`CREATE INDEX plugin_tasks_by_plugin ON plugin_tasks(plugin_key, created_at)`,
		}},
		// input_preview is a one-line title; input_text keeps the whole
		// message the turn opened with, and mid_turn_json the messages the
		// user sent while the turn ran.
		{Version: 61, Name: "request_input_text", Statements: []string{
			`ALTER TABLE request_records ADD COLUMN input_text TEXT`,
			`ALTER TABLE request_records ADD COLUMN mid_turn_json TEXT`,
		}},
		// A Responses client can change the reasoning level mid conversation
		// with a configuration_update input item, leaving reasoning_effort
		// as it was; the record keeps both.
		{Version: 62, Name: "request_reasoning_effort_update", Statements: []string{
			`ALTER TABLE request_records ADD COLUMN reasoning_effort_update TEXT`,
		}},
		{Version: 63, Name: "gemini_validated_tool_observations", Statements: []string{
			// Local connection identity stays outside the synchronized service document.
			`CREATE TABLE service_upstream_revisions (
    service_id TEXT PRIMARY KEY REFERENCES services(id) ON DELETE CASCADE,
    revision TEXT NOT NULL DEFAULT (hex(randomblob(16)))
)`,
			`INSERT INTO service_upstream_revisions (service_id) SELECT id FROM services`,
			`CREATE TRIGGER service_initial_upstream_revision AFTER INSERT ON services BEGIN
    INSERT OR REPLACE INTO service_upstream_revisions (service_id) VALUES (NEW.id);
END`,
			// The model and wire protocol are matched separately on each attempt.
			// Keep the connection revision through renames, catalog edits and OAuth refreshes.
			`CREATE TRIGGER service_upstream_changed AFTER UPDATE OF document_json ON services
WHEN CASE WHEN json_valid(OLD.document_json) AND json_valid(NEW.document_json) THEN
     json_extract(OLD.document_json, '$.kind', '$.http.base_url', '$.http.auth', '$.http.vertex', '$.proxy', '$.plugin',
        '$.subscription.provider', '$.subscription.provider_account_id', '$.subscription.mode') IS NOT
     json_extract(NEW.document_json, '$.kind', '$.http.base_url', '$.http.auth', '$.http.vertex', '$.proxy', '$.plugin',
        '$.subscription.provider', '$.subscription.provider_account_id', '$.subscription.mode')
     ELSE 1 END
BEGIN
    UPDATE service_upstream_revisions SET revision = hex(randomblob(16)) WHERE service_id = NEW.id;
END`,
			`CREATE TRIGGER service_upstream_key_added AFTER INSERT ON service_credentials BEGIN
    UPDATE service_upstream_revisions SET revision = hex(randomblob(16)) WHERE service_id = NEW.service_id;
END`,
			`CREATE TRIGGER service_upstream_key_changed AFTER UPDATE OF updated_at ON service_credentials
WHEN OLD.credential_value IS NOT NEW.credential_value BEGIN
    UPDATE service_upstream_revisions SET revision = hex(randomblob(16)) WHERE service_id = NEW.service_id;
END`,
			`CREATE TRIGGER service_upstream_key_removed AFTER DELETE ON service_credentials BEGIN
    UPDATE service_upstream_revisions SET revision = hex(randomblob(16)) WHERE service_id = OLD.service_id;
END`,
			`ALTER TABLE request_records ADD COLUMN gemini_tool_route TEXT`,
			`ALTER TABLE request_records ADD COLUMN gemini_validated_accepted INTEGER NOT NULL DEFAULT 0`,
			// Older requests did not record their outbound mode or connection revision.
			// Bind only errors attributable to the service configuration at upgrade.
			`UPDATE request_records AS r SET gemini_tool_route = u.revision
FROM services AS s JOIN service_upstream_revisions AS u ON u.service_id = s.id
WHERE r.service_id = s.id AND rtrim(r.started_at, 'Z') >= rtrim(s.updated_at, 'Z')
    AND r.status = 'failed' AND r.completed_at IS NOT NULL
    AND r.streaming = 1 AND r.input_protocol = 'google.generate_content'
    AND CASE WHEN json_valid(r.plan_json) AND json_valid(r.error_json)
                  AND (r.recovery_json IS NULL OR json_valid(r.recovery_json)) THEN
        r.plan_json ->> 'upstream_protocol' = r.input_protocol
        AND r.error_json ->> 'code' = 'upstream_http_error' AND r.error_json ->> '$.upstream.status' = 400
        AND coalesce(r.error_json ->> '$.upstream.truncated', 0) = 0
    ELSE 0 END`,
			`CREATE INDEX request_records_gemini_tools_idx ON request_records
    (service_id, gemini_tool_route, recovery_json ->> 'upstream_model',
     rtrim(completed_at, 'Z') DESC, gemini_validated_accepted DESC, id DESC) WHERE gemini_tool_route IS NOT NULL`,
		}},
		{Version: 64, Name: "request_client_host", Statements: []string{
			`ALTER TABLE request_records ADD COLUMN client_host TEXT`,
		}},
		{Version: 65, Name: "service_key_credentials", Statements: []string{
			`CREATE TABLE service_key_credentials (
    service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
    key_id TEXT NOT NULL,
    credential_value BLOB NOT NULL,
    sealed INTEGER NOT NULL DEFAULT 0 CHECK(sealed IN (0, 1)),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (service_id, key_id),
    CHECK((sealed = 0 AND length(credential_value) BETWEEN 1 AND 16384)
       OR (sealed = 1 AND length(credential_value) BETWEEN 30 AND 16413))
)`,
			`CREATE TRIGGER service_upstream_pool_key_added AFTER INSERT ON service_key_credentials BEGIN
    UPDATE service_upstream_revisions SET revision = hex(randomblob(16)) WHERE service_id = NEW.service_id;
END`,
			`CREATE TRIGGER service_upstream_pool_key_changed AFTER UPDATE OF updated_at ON service_key_credentials
WHEN OLD.credential_value IS NOT NEW.credential_value BEGIN
    UPDATE service_upstream_revisions SET revision = hex(randomblob(16)) WHERE service_id = NEW.service_id;
END`,
			`CREATE TRIGGER service_upstream_pool_key_removed AFTER DELETE ON service_key_credentials BEGIN
    UPDATE service_upstream_revisions SET revision = hex(randomblob(16)) WHERE service_id = OLD.service_id;
END`,
			`CREATE TRIGGER config_change_service_key_credentials AFTER INSERT ON service_key_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service_key_credential', NEW.service_id || '/' || NEW.key_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_service_key_credentials_update AFTER UPDATE ON service_key_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service_key_credential', NEW.service_id || '/' || NEW.key_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`CREATE TRIGGER config_change_service_key_credentials_delete AFTER DELETE ON service_key_credentials BEGIN
    INSERT INTO config_change_log (entity_kind, entity_id, changed_at) VALUES ('service_key_credential', OLD.service_id || '/' || OLD.key_id, strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now'));
END`,
			`ALTER TABLE response_affinities ADD COLUMN key_id TEXT NOT NULL DEFAULT ''`,
		}},
		{Version: 66, Name: "acp_call_history_and_request_links", Statements: []string{
			`CREATE TABLE acp_relay_calls (
    seq INTEGER PRIMARY KEY,
    instance TEXT NOT NULL,
    id TEXT NOT NULL,
    state TEXT NOT NULL CHECK(state IN ('running', 'completed', 'cancelled', 'failed')),
    started_at INTEGER NOT NULL,
    ended_at INTEGER,
    summary BLOB NOT NULL,
    detail BLOB NOT NULL,
    UNIQUE (id, instance)
)`,
			`CREATE INDEX acp_relay_calls_recent ON acp_relay_calls (instance, seq DESC)`,
			`CREATE INDEX acp_relay_calls_state ON acp_relay_calls (instance, state, seq DESC)`,
			`ALTER TABLE request_records ADD COLUMN acp_call_id TEXT`,
			`CREATE INDEX request_records_acp_call ON request_records (acp_call_id) WHERE acp_call_id IS NOT NULL`,
		}},
		{Version: 67, Name: "request_session_branches", Statements: []string{
			// A fork is a link between two retained sessions. Neither owns the
			// other's requests, and the first call can expire before the rest.
			`CREATE TABLE request_session_branches (
    session_id TEXT PRIMARY KEY,
    source_session_id TEXT NOT NULL CHECK (source_session_id <> session_id)
)`,
			`CREATE INDEX request_session_branches_source_idx ON request_session_branches (source_session_id)`,
			`CREATE TRIGGER request_session_branches_cleanup AFTER DELETE ON request_records
WHEN OLD.parent_request_id IS NULL AND OLD.session_id IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM request_records
                    WHERE parent_request_id IS NULL AND COALESCE(session_id, id) = OLD.session_id)
BEGIN
    DELETE FROM request_session_branches
    WHERE session_id = OLD.session_id OR source_session_id = OLD.session_id;
END`,
		}},
	}
}

// ContextActivityFilter picks the root calls whose history shows a memory
// file written or read, or a skill loaded. Queries that look them up repeat
// it word for word, so SQLite can use request_records_context_activity_idx.
const ContextActivityFilter = `(json_type(context_json, '$.memory_writes') IS NOT NULL
    OR json_type(context_json, '$.memory_reads') IS NOT NULL
    OR json_type(context_json, '$.skills_used') IS NOT NULL)`
