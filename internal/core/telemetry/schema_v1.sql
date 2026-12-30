CREATE TABLE telemetry_meta (
    id INTEGER PRIMARY KEY CHECK(id = 1),
    retained_since_ms INTEGER NOT NULL,
    created_at_ms INTEGER NOT NULL,
    unclean_recoveries INTEGER NOT NULL DEFAULT 0 CHECK(unclean_recoveries >= 0),
    last_recovered_interrupted INTEGER NOT NULL DEFAULT 0 CHECK(last_recovered_interrupted >= 0),
    last_recovery_at_ms INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE telemetry_reservations (
    reservation_id TEXT PRIMARY KEY CHECK(reservation_id <> ''),
    request_id TEXT NOT NULL UNIQUE CHECK(request_id <> ''),
    virtual_key_id TEXT NOT NULL,
    billing_tier TEXT NOT NULL CHECK(billing_tier IN ('tier0_subscription', 'tier1_metered')),
    reserved_micros INTEGER NOT NULL CHECK(reserved_micros >= 0 AND (billing_tier = 'tier1_metered' OR reserved_micros = 0)),
    settled_actual_micros INTEGER NOT NULL DEFAULT 0 CHECK(settled_actual_micros >= 0 AND (billing_tier = 'tier1_metered' OR settled_actual_micros = 0)),
    currency TEXT NOT NULL DEFAULT 'USD' CHECK(currency <> ''),
    state TEXT NOT NULL CHECK(state IN ('reserved', 'settled', 'released', 'interrupted_unsettled')),
    created_at_ms INTEGER NOT NULL,
    updated_at_ms INTEGER NOT NULL
) STRICT;
CREATE INDEX telemetry_reservations_by_key_time ON telemetry_reservations(virtual_key_id, created_at_ms DESC);
CREATE INDEX telemetry_reservations_by_state ON telemetry_reservations(state) WHERE state = 'reserved';

CREATE TABLE telemetry_traces (
    request_id TEXT PRIMARY KEY CHECK(request_id <> ''),
    root_request_id TEXT NOT NULL DEFAULT '',
    parent_request_id TEXT NOT NULL DEFAULT '',
    node_id TEXT NOT NULL DEFAULT 'local',
    scope TEXT NOT NULL DEFAULT 'default',
    virtual_key_id TEXT NOT NULL DEFAULT '',
    protocol TEXT NOT NULL DEFAULT '',
    requested_model TEXT NOT NULL DEFAULT '',
    continuation TEXT NOT NULL DEFAULT '',
    billing_tier TEXT NOT NULL DEFAULT 'tier0_subscription' CHECK(billing_tier IN ('tier0_subscription', 'tier1_metered')),
    status_code INTEGER NOT NULL DEFAULT 0,
    outcome TEXT NOT NULL DEFAULT '',
    attempt_count INTEGER NOT NULL DEFAULT 0 CHECK(attempt_count >= 0),
    published INTEGER NOT NULL DEFAULT 0 CHECK(published IN (0, 1)),
    ttft_ms INTEGER NOT NULL DEFAULT 0 CHECK(ttft_ms >= 0),
    duration_ms INTEGER NOT NULL DEFAULT 0 CHECK(duration_ms >= 0),
    started_at_ms INTEGER NOT NULL,
    completed_at_ms INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX telemetry_traces_by_time ON telemetry_traces(started_at_ms DESC, request_id);
CREATE INDEX telemetry_traces_by_root ON telemetry_traces(root_request_id) WHERE root_request_id <> '';

CREATE TABLE telemetry_attempts (
    request_id TEXT NOT NULL CHECK(request_id <> ''),
    attempt_no INTEGER NOT NULL CHECK(attempt_no > 0),
    node_id TEXT NOT NULL DEFAULT 'local',
    provider_id TEXT NOT NULL DEFAULT '',
    account_id TEXT NOT NULL DEFAULT '',
    upstream_model TEXT NOT NULL DEFAULT '',
    protocol TEXT NOT NULL DEFAULT '',
    status_code INTEGER NOT NULL DEFAULT 0,
    outcome TEXT NOT NULL DEFAULT '',
    error_kind TEXT NOT NULL DEFAULT '',
    route_generation INTEGER NOT NULL DEFAULT 0 CHECK(route_generation >= 0),
    ttft_ms INTEGER NOT NULL DEFAULT 0 CHECK(ttft_ms >= 0),
    duration_ms INTEGER NOT NULL DEFAULT 0 CHECK(duration_ms >= 0),
    started_at_ms INTEGER NOT NULL,
    completed_at_ms INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY(request_id, attempt_no)
) STRICT;

CREATE TABLE telemetry_ledger (
    request_id TEXT NOT NULL CHECK(request_id <> ''),
    attempt_no INTEGER NOT NULL CHECK(attempt_no > 0),
    reservation_id TEXT NOT NULL REFERENCES telemetry_reservations(reservation_id),
    root_request_id TEXT NOT NULL DEFAULT '',
    parent_request_id TEXT NOT NULL DEFAULT '',
    node_id TEXT NOT NULL DEFAULT 'local',
    virtual_key_id TEXT NOT NULL DEFAULT '',
    provider_id TEXT NOT NULL DEFAULT '',
    account_id TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    billing_tier TEXT NOT NULL CHECK(billing_tier IN ('tier0_subscription', 'tier1_metered')),
    cache_class TEXT NOT NULL CHECK(cache_class IN ('none', 'gateway_response_cache', 'upstream_prompt_cache', 'shadow_traffic')),
    gateway_cache_hit INTEGER NOT NULL DEFAULT 0 CHECK(gateway_cache_hit IN (0, 1)),
    input_uncached_tokens INTEGER NOT NULL DEFAULT 0 CHECK(input_uncached_tokens >= 0),
    upstream_cache_read_tokens INTEGER NOT NULL DEFAULT 0 CHECK(upstream_cache_read_tokens >= 0),
    upstream_cache_write_5m_tokens INTEGER NOT NULL DEFAULT 0 CHECK(upstream_cache_write_5m_tokens >= 0),
    upstream_cache_write_1h_tokens INTEGER NOT NULL DEFAULT 0 CHECK(upstream_cache_write_1h_tokens >= 0),
    output_tokens INTEGER NOT NULL DEFAULT 0 CHECK(output_tokens >= 0),
    reasoning_tokens INTEGER NOT NULL DEFAULT 0 CHECK(reasoning_tokens >= 0),
    cost_total_micros INTEGER NOT NULL DEFAULT 0 CHECK(cost_total_micros >= 0),
    currency TEXT NOT NULL DEFAULT 'USD' CHECK(currency <> ''),
    recorded_at_ms INTEGER NOT NULL,
    PRIMARY KEY(request_id, attempt_no),
    CHECK (gateway_cache_hit = 0 OR cost_total_micros = 0),
    CHECK (billing_tier = 'tier1_metered' OR cost_total_micros = 0),
    CHECK (cache_class <> 'gateway_response_cache' OR cost_total_micros = 0),
    CHECK (cache_class <> 'shadow_traffic' OR cost_total_micros = 0)
) STRICT;
CREATE INDEX telemetry_ledger_by_time ON telemetry_ledger(recorded_at_ms ASC, request_id);
CREATE INDEX telemetry_ledger_by_reservation ON telemetry_ledger(reservation_id);
CREATE INDEX telemetry_ledger_by_key_time ON telemetry_ledger(virtual_key_id, recorded_at_ms DESC);

CREATE TABLE flight_records (
    request_id TEXT PRIMARY KEY CHECK(request_id <> ''),
    virtual_key_id TEXT NOT NULL,
    dek_generation INTEGER NOT NULL CHECK(dek_generation > 0),
    ciphertext BLOB NOT NULL,
    ciphertext_bytes INTEGER NOT NULL CHECK(ciphertext_bytes >= 0 AND ciphertext_bytes = length(ciphertext)),
    payload_truncated INTEGER NOT NULL DEFAULT 0 CHECK(payload_truncated IN (0, 1)),
    created_at_ms INTEGER NOT NULL,
    expires_at_ms INTEGER NOT NULL CHECK(expires_at_ms >= created_at_ms)
) STRICT;
CREATE INDEX flight_records_by_created ON flight_records(created_at_ms ASC, request_id ASC);
CREATE INDEX flight_records_by_expires ON flight_records(expires_at_ms ASC);
CREATE INDEX flight_records_by_gen ON flight_records(dek_generation);

CREATE TABLE flight_recorder_meta (
    id INTEGER PRIMARY KEY CHECK(id = 1),
    status TEXT NOT NULL CHECK(status IN ('active_clean', 'disabled', 'shredding', 'shred_incomplete', 'vault_unavailable')),
    active_dek_gen INTEGER NOT NULL CHECK(active_dek_gen >= 0),
    target_dek_gen INTEGER NOT NULL CHECK(target_dek_gen >= 0),
    updated_at_ms INTEGER NOT NULL
) STRICT;

PRAGMA user_version = 1;
