CREATE TABLE control_nodes (
    node_id TEXT PRIMARY KEY CHECK(node_id <> ''),
    name TEXT NOT NULL CHECK(name <> ''),
    kind TEXT NOT NULL CHECK(kind IN ('local', 'remote')),
    base_url TEXT NOT NULL,
    management_secret_ref TEXT NOT NULL DEFAULT '',
    inference_secret_ref TEXT NOT NULL DEFAULT '',
    known_ips_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(known_ips_json)),
    server_version TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0, 1)),
    read_only_lock INTEGER NOT NULL DEFAULT 1 CHECK(read_only_lock IN (0, 1)),
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

INSERT INTO control_nodes (
    node_id, name, kind, base_url, management_secret_ref, inference_secret_ref,
    known_ips_json, server_version, enabled, read_only_lock, sort_order, created_at, updated_at
) VALUES (
    'local', 'Local Relay Edge', 'local', 'http://127.0.0.1:8317', '', '',
    '[]', 'builtin', 1, 0, 0, 0, 0
);

CREATE TABLE control_virtual_keys (
    virtual_key_id TEXT PRIMARY KEY CHECK(virtual_key_id <> ''),
    name TEXT NOT NULL CHECK(name <> ''),
    scope TEXT NOT NULL DEFAULT 'default' CHECK(scope <> ''),
    key_hash TEXT NOT NULL UNIQUE CHECK(key_hash <> ''),
    key_hint TEXT NOT NULL DEFAULT '',
    primary_tier TEXT NOT NULL DEFAULT 'tier0_subscription' CHECK(primary_tier IN ('tier0_subscription', 'tier1_metered')),
    spillover_policy TEXT NOT NULL DEFAULT 'fail_closed' CHECK(spillover_policy IN ('fail_closed', 'allow')),
    budget_limit_micros INTEGER NOT NULL DEFAULT 0 CHECK(budget_limit_micros >= 0),
    budget_window TEXT NOT NULL DEFAULT 'daily' CHECK(budget_window IN ('daily', 'weekly', 'monthly', 'total')),
    flight_recorder_enabled INTEGER NOT NULL DEFAULT 1 CHECK(flight_recorder_enabled IN (0, 1)),
    allowed_models_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(allowed_models_json)),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0, 1)),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE control_routing_rules (
    rule_id TEXT PRIMARY KEY CHECK(rule_id <> ''),
    name TEXT NOT NULL CHECK(name <> ''),
    priority INTEGER NOT NULL,
    match_scope TEXT NOT NULL DEFAULT '*',
    match_protocol TEXT NOT NULL DEFAULT '*',
    match_model_glob TEXT NOT NULL DEFAULT '*',
    target_node_id TEXT NOT NULL REFERENCES control_nodes(node_id) ON DELETE CASCADE,
    target_provider TEXT NOT NULL DEFAULT '',
    target_model TEXT NOT NULL DEFAULT '',
    billing_tier TEXT NOT NULL DEFAULT 'tier0_subscription' CHECK(billing_tier IN ('tier0_subscription', 'tier1_metered')),
    spillover_policy TEXT NOT NULL DEFAULT 'fail_closed' CHECK(spillover_policy IN ('fail_closed', 'allow')),
    fallback_chain_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(fallback_chain_json)),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0, 1)),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX control_routing_rules_priority ON control_routing_rules(priority ASC, rule_id ASC);

CREATE TABLE control_desired_changes (
    change_id TEXT PRIMARY KEY CHECK(change_id <> ''),
    node_id TEXT NOT NULL REFERENCES control_nodes(node_id) ON DELETE CASCADE,
    plan_hash TEXT NOT NULL CHECK(plan_hash <> ''),
    intent_kind TEXT NOT NULL CHECK(intent_kind <> ''),
    payload_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(payload_json)),
    phase TEXT NOT NULL CHECK(phase IN ('planned', 'submitted', 'verified', 'drifted', 'failed')),
    runtime_evidence TEXT NOT NULL DEFAULT 'unverified' CHECK(runtime_evidence IN ('matched', 'mismatched', 'unverified', 'read_failed')),
    persisted_evidence TEXT NOT NULL DEFAULT 'unverified' CHECK(persisted_evidence IN ('matched', 'mismatched', 'unverified', 'read_failed')),
    error_code TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX control_desired_changes_by_node ON control_desired_changes(node_id, created_at DESC);

CREATE TABLE control_migration_journal (
    import_id TEXT PRIMARY KEY CHECK(import_id <> ''),
    source_digest TEXT NOT NULL,
    target_node_id TEXT NOT NULL,
    phase TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
