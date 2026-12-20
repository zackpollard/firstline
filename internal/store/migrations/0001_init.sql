-- One schema for SQLite and Postgres. {{serial}} is the only dialect difference.
-- Times are unix milliseconds. *_enc columns are sealed with secretbox.

CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    managed    BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at BIGINT NOT NULL
);

CREATE TABLE secrets (
    key        TEXT PRIMARY KEY,
    value_enc  TEXT NOT NULL,
    updated_at BIGINT NOT NULL
);

-- People ---------------------------------------------------------------------

CREATE TABLE users (
    id            TEXT PRIMARY KEY,
    email         TEXT NOT NULL UNIQUE,
    name          TEXT NOT NULL,
    role          TEXT NOT NULL,
    password_hash TEXT NOT NULL DEFAULT '',
    oidc_subject  TEXT UNIQUE,
    role_from_sso BOOLEAN NOT NULL DEFAULT FALSE,
    timezone      TEXT NOT NULL DEFAULT 'UTC',
    hours         TEXT NOT NULL DEFAULT '[]',
    managed_fields TEXT NOT NULL DEFAULT '{}',
    disabled      BOOLEAN NOT NULL DEFAULT FALSE,
    managed       BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    BIGINT NOT NULL,
    updated_at    BIGINT NOT NULL,
    last_login_at BIGINT
);

CREATE TABLE sessions (
    id           TEXT PRIMARY KEY,
    token_hash   TEXT NOT NULL UNIQUE,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    user_agent   TEXT NOT NULL DEFAULT '',
    created_at   BIGINT NOT NULL,
    last_seen_at BIGINT NOT NULL,
    expires_at   BIGINT NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);

CREATE TABLE api_tokens (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE,
    hint         TEXT NOT NULL,
    scope        TEXT NOT NULL,
    created_by   TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at   BIGINT NOT NULL,
    expires_at   BIGINT,
    last_used_at BIGINT
);

-- Components -----------------------------------------------------------------

CREATE TABLE component_groups (
    id         TEXT PRIMARY KEY,
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    position   INTEGER NOT NULL DEFAULT 0,
    collapsed  BOOLEAN NOT NULL DEFAULT FALSE,
    managed    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);

CREATE TABLE runners (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    public_key   TEXT NOT NULL,
    labels       TEXT NOT NULL DEFAULT '{}',
    tools        TEXT NOT NULL DEFAULT '[]',
    version      TEXT NOT NULL DEFAULT '',
    os           TEXT NOT NULL DEFAULT '',
    arch         TEXT NOT NULL DEFAULT '',
    replica_id   TEXT,
    connected_at BIGINT,
    last_seen_at BIGINT,
    revoked_at   BIGINT,
    created_at   BIGINT NOT NULL
);

-- Components name the policy that pages about them, so this comes first.
CREATE TABLE escalation_policies (
    id         TEXT PRIMARY KEY,
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    steps      TEXT NOT NULL DEFAULT '[]',
    repeat     INTEGER NOT NULL DEFAULT 2,
    managed    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);

CREATE TABLE components (
    id                   TEXT PRIMARY KEY,
    slug                 TEXT NOT NULL UNIQUE,
    name                 TEXT NOT NULL,
    description          TEXT NOT NULL DEFAULT '',
    group_id             TEXT REFERENCES component_groups(id) ON DELETE SET NULL,
    position             INTEGER NOT NULL DEFAULT 0,
    public               BOOLEAN NOT NULL DEFAULT FALSE,
    critical             BOOLEAN NOT NULL DEFAULT FALSE,
    always_page          BOOLEAN NOT NULL DEFAULT FALSE,
    escalation_policy_id TEXT REFERENCES escalation_policies(id),
    runner_id            TEXT REFERENCES runners(id) ON DELETE SET NULL,
    status               TEXT NOT NULL DEFAULT 'operational',
    status_since         BIGINT NOT NULL,
    override_status      TEXT,
    override_reason      TEXT NOT NULL DEFAULT '',
    managed              BOOLEAN NOT NULL DEFAULT FALSE,
    created_at           BIGINT NOT NULL,
    updated_at           BIGINT NOT NULL
);
CREATE INDEX components_group ON components(group_id);
CREATE INDEX components_escalation ON components(escalation_policy_id);

CREATE TABLE component_deps (
    component_id TEXT NOT NULL REFERENCES components(id) ON DELETE CASCADE,
    depends_on   TEXT NOT NULL REFERENCES components(id) ON DELETE CASCADE,
    PRIMARY KEY (component_id, depends_on)
);
CREATE INDEX component_deps_up ON component_deps(depends_on);

CREATE TABLE status_intervals (
    id           TEXT PRIMARY KEY,
    component_id TEXT NOT NULL REFERENCES components(id) ON DELETE CASCADE,
    status       TEXT NOT NULL,
    started_at   BIGINT NOT NULL,
    ended_at     BIGINT
);
CREATE INDEX status_intervals_component ON status_intervals(component_id, started_at);
CREATE UNIQUE INDEX status_intervals_open ON status_intervals(component_id) WHERE ended_at IS NULL;

-- Maintenance ----------------------------------------------------------------

CREATE TABLE maintenances (
    id           TEXT PRIMARY KEY,
    title        TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL,
    public       BOOLEAN NOT NULL DEFAULT TRUE,
    starts_at    BIGINT NOT NULL,
    ends_at      BIGINT NOT NULL,
    started_at   BIGINT,
    completed_at BIGINT,
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   BIGINT NOT NULL,
    updated_at   BIGINT NOT NULL
);
CREATE INDEX maintenances_status ON maintenances(status, starts_at);

CREATE TABLE maintenance_components (
    maintenance_id TEXT NOT NULL REFERENCES maintenances(id) ON DELETE CASCADE,
    component_id   TEXT NOT NULL REFERENCES components(id) ON DELETE CASCADE,
    PRIMARY KEY (maintenance_id, component_id)
);

-- Incidents ------------------------------------------------------------------

CREATE TABLE incidents (
    id                TEXT PRIMARY KEY,
    number            BIGINT NOT NULL UNIQUE,
    title             TEXT NOT NULL,
    public_title      TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL,
    severity          TEXT NOT NULL,
    title_locked      BOOLEAN NOT NULL DEFAULT FALSE,
    severity_locked   BOOLEAN NOT NULL DEFAULT FALSE,
    public            BOOLEAN NOT NULL DEFAULT FALSE,
    public_locked     BOOLEAN NOT NULL DEFAULT FALSE,
    automatic         BOOLEAN NOT NULL DEFAULT FALSE,
    hold_resolve      BOOLEAN NOT NULL DEFAULT FALSE,
    owner_kind        TEXT NOT NULL DEFAULT 'none',
    owner_id          TEXT NOT NULL DEFAULT '',
    summary           TEXT NOT NULL DEFAULT '',
    postmortem        TEXT NOT NULL DEFAULT '',
    postmortem_public BOOLEAN NOT NULL DEFAULT FALSE,
    opened_at         BIGINT NOT NULL,
    active_since      BIGINT NOT NULL,
    acknowledged_at   BIGINT,
    stable_since      BIGINT,
    resolved_at       BIGINT,
    updated_at        BIGINT NOT NULL,
    version           BIGINT NOT NULL DEFAULT 1
);
CREATE INDEX incidents_status ON incidents(status, opened_at);
CREATE INDEX incidents_resolved ON incidents(resolved_at);

CREATE TABLE incident_components (
    incident_id   TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    component_id  TEXT NOT NULL REFERENCES components(id) ON DELETE CASCADE,
    impact        TEXT NOT NULL DEFAULT 'none',
    manual_impact TEXT CHECK (manual_impact IN ('degraded', 'outage')),
    worst_impact  TEXT NOT NULL DEFAULT 'none',
    root          BOOLEAN NOT NULL DEFAULT FALSE,
    added_at      BIGINT NOT NULL,
    recovered_at  BIGINT,
    PRIMARY KEY (incident_id, component_id)
);
CREATE INDEX incident_components_component ON incident_components(component_id);

CREATE TABLE updates (
    id             TEXT PRIMARY KEY,
    incident_id    TEXT REFERENCES incidents(id) ON DELETE CASCADE,
    maintenance_id TEXT REFERENCES maintenances(id) ON DELETE CASCADE,
    status         TEXT NOT NULL,
    body           TEXT NOT NULL,
    actor_kind     TEXT NOT NULL,
    actor_id       TEXT NOT NULL DEFAULT '',
    created_at     BIGINT NOT NULL,
    edited_at      BIGINT
);
CREATE INDEX updates_incident ON updates(incident_id, created_at);
CREATE INDEX updates_maintenance ON updates(maintenance_id, created_at);

CREATE TABLE timeline (
    seq         {{serial}},
    id          TEXT NOT NULL UNIQUE,
    incident_id TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL,
    actor_kind  TEXT NOT NULL,
    actor_id    TEXT NOT NULL DEFAULT '',
    title       TEXT NOT NULL,
    body        TEXT NOT NULL DEFAULT '',
    data        TEXT NOT NULL DEFAULT '{}',
    created_at  BIGINT NOT NULL
);
CREATE INDEX timeline_incident ON timeline(incident_id, seq);

-- Signals --------------------------------------------------------------------

CREATE TABLE sources (
    id           TEXT PRIMARY KEY,
    kind         TEXT NOT NULL,
    name         TEXT NOT NULL UNIQUE,
    token_hash   TEXT NOT NULL UNIQUE,
    token_hint   TEXT NOT NULL DEFAULT '',
    config       TEXT NOT NULL DEFAULT '{}',
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    managed      BOOLEAN NOT NULL DEFAULT FALSE,
    last_seen_at BIGINT,
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   BIGINT NOT NULL,
    updated_at   BIGINT NOT NULL
);

CREATE TABLE checks (
    id                TEXT PRIMARY KEY,
    source_id         TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    external_key      TEXT NOT NULL,
    name              TEXT NOT NULL,
    component_id      TEXT REFERENCES components(id) ON DELETE SET NULL,
    impact            TEXT,
    reported_impact   TEXT NOT NULL DEFAULT 'outage',
    grace_seconds     BIGINT,
    muted             BOOLEAN NOT NULL DEFAULT FALSE,
    configured        BOOLEAN NOT NULL DEFAULT FALSE,
    state             TEXT NOT NULL DEFAULT 'unknown',
    state_since       BIGINT NOT NULL,
    bad_since         BIGINT,
    summary           TEXT NOT NULL DEFAULT '',
    labels            TEXT NOT NULL DEFAULT '{}',
    url               TEXT NOT NULL DEFAULT '',
    incident_id       TEXT REFERENCES incidents(id) ON DELETE SET NULL,
    last_incident_id  TEXT REFERENCES incidents(id) ON DELETE SET NULL,
    suppressed_by     TEXT REFERENCES maintenances(id) ON DELETE SET NULL,
    suppressed_until  BIGINT,
    managed           BOOLEAN NOT NULL DEFAULT FALSE,
    last_seen_at      BIGINT NOT NULL,
    created_at        BIGINT NOT NULL,
    UNIQUE (source_id, external_key)
);
CREATE INDEX checks_state ON checks(state, incident_id);
CREATE INDEX checks_component ON checks(component_id);
CREATE INDEX checks_incident ON checks(incident_id);

-- Decide what a check belongs to before it ever fires. First match wins.
CREATE TABLE check_rules (
    id            TEXT PRIMARY KEY,
    position      INTEGER NOT NULL,
    source_id     TEXT REFERENCES sources(id) ON DELETE CASCADE,
    match_name    TEXT NOT NULL DEFAULT '',
    match_labels  TEXT NOT NULL DEFAULT '{}',
    component_id  TEXT REFERENCES components(id) ON DELETE CASCADE,
    impact        TEXT,
    grace_seconds BIGINT,
    muted         BOOLEAN NOT NULL DEFAULT FALSE,
    managed       BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    BIGINT NOT NULL,
    updated_at    BIGINT NOT NULL
);
CREATE INDEX check_rules_position ON check_rules(position);

-- counted_component is the one the check last counted on, so a move is noticed
-- after an edit has rewritten the check itself.
CREATE TABLE incident_checks (
    incident_id       TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    check_id          TEXT NOT NULL REFERENCES checks(id) ON DELETE CASCADE,
    joined_at         BIGINT NOT NULL,
    cleared_at        BIGINT,
    counted_component TEXT REFERENCES components(id) ON DELETE SET NULL,
    PRIMARY KEY (incident_id, check_id)
);
CREATE INDEX incident_checks_check ON incident_checks(check_id);

CREATE TABLE alerts (
    id              TEXT PRIMARY KEY,
    source_id       TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    check_id        TEXT NOT NULL REFERENCES checks(id) ON DELETE CASCADE,
    idempotency_key TEXT NOT NULL,
    state           TEXT NOT NULL,
    title           TEXT NOT NULL,
    summary         TEXT NOT NULL DEFAULT '',
    payload         TEXT NOT NULL DEFAULT '',
    occurred_at     BIGINT NOT NULL,
    received_at     BIGINT NOT NULL,
    UNIQUE (source_id, idempotency_key)
);
CREATE INDEX alerts_check ON alerts(check_id, occurred_at);
CREATE INDEX alerts_received ON alerts(received_at);

CREATE TABLE monitors (
    id               TEXT PRIMARY KEY,
    kind             TEXT NOT NULL,
    name             TEXT NOT NULL UNIQUE,
    check_id         TEXT NOT NULL UNIQUE REFERENCES checks(id) ON DELETE CASCADE,
    config           TEXT NOT NULL DEFAULT '{}',
    interval_seconds BIGINT NOT NULL,
    timeout_seconds  BIGINT NOT NULL DEFAULT 10,
    failures_to_fire INTEGER NOT NULL DEFAULT 2,
    failures         INTEGER NOT NULL DEFAULT 0,
    token_hash       TEXT UNIQUE,
    token_hint       TEXT NOT NULL DEFAULT '',
    enabled          BOOLEAN NOT NULL DEFAULT TRUE,
    managed          BOOLEAN NOT NULL DEFAULT FALSE,
    last_ok_at       BIGINT,
    last_run_at      BIGINT,
    next_run_at      BIGINT NOT NULL,
    last_error       TEXT NOT NULL DEFAULT '',
    last_latency_ms  BIGINT,
    created_at       BIGINT NOT NULL,
    updated_at       BIGINT NOT NULL
);
CREATE INDEX monitors_next ON monitors(enabled, next_run_at);

-- Paging ---------------------------------------------------------------------

CREATE TABLE channels (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL,
    name        TEXT NOT NULL,
    config_enc  TEXT NOT NULL,
    summary     TEXT NOT NULL DEFAULT '',
    hook_hash   TEXT UNIQUE,
    position    INTEGER NOT NULL DEFAULT 0,
    urgent_only BOOLEAN NOT NULL DEFAULT FALSE,
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    managed     BOOLEAN NOT NULL DEFAULT FALSE,
    tested_at   BIGINT,
    last_error  TEXT NOT NULL DEFAULT '',
    created_at  BIGINT NOT NULL,
    updated_at  BIGINT NOT NULL
);
CREATE INDEX channels_user ON channels(user_id, position);

CREATE TABLE rotas (
    id         TEXT PRIMARY KEY,
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    timezone   TEXT NOT NULL DEFAULT 'UTC',
    starts_at  BIGINT NOT NULL,
    shift_days INTEGER NOT NULL DEFAULT 7,
    members    TEXT NOT NULL DEFAULT '[]',
    managed    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);

CREATE TABLE rota_overrides (
    id         TEXT PRIMARY KEY,
    rota_id    TEXT NOT NULL REFERENCES rotas(id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    starts_at  BIGINT NOT NULL,
    ends_at    BIGINT NOT NULL,
    created_at BIGINT NOT NULL
);
CREATE INDEX rota_overrides_rota ON rota_overrides(rota_id, starts_at);

CREATE TABLE pages (
    id           TEXT PRIMARY KEY,
    incident_id  TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    policy_id    TEXT REFERENCES escalation_policies(id) ON DELETE SET NULL,
    urgency      TEXT NOT NULL,
    status       TEXT NOT NULL,
    title        TEXT NOT NULL,
    body         TEXT NOT NULL DEFAULT '',
    reasons      TEXT NOT NULL DEFAULT '[]',
    step         INTEGER NOT NULL DEFAULT 0,
    round        INTEGER NOT NULL DEFAULT 0,
    rounds_left  INTEGER NOT NULL DEFAULT 0,
    lead_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
    next_at      BIGINT,
    created_at   BIGINT NOT NULL,
    acked_at     BIGINT,
    acked_by     TEXT REFERENCES users(id) ON DELETE SET NULL,
    reminded_at  BIGINT,
    ended_at     BIGINT,
    updated_at   BIGINT NOT NULL
);
CREATE INDEX pages_due ON pages(status, next_at);
CREATE INDEX pages_incident ON pages(incident_id, created_at);
CREATE UNIQUE INDEX pages_live ON pages(incident_id) WHERE status IN ('held', 'active');

CREATE TABLE page_deliveries (
    id              TEXT PRIMARY KEY,
    page_id         TEXT NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    channel_id      TEXT REFERENCES channels(id) ON DELETE SET NULL,
    channel_kind    TEXT NOT NULL,
    step            INTEGER NOT NULL,
    round           INTEGER NOT NULL,
    status          TEXT NOT NULL,
    attempts        INTEGER NOT NULL DEFAULT 0,
    next_attempt_at BIGINT,
    provider_ref    TEXT NOT NULL DEFAULT '',
    cancel_token_enc TEXT NOT NULL DEFAULT '',
    ack_hash        TEXT NOT NULL UNIQUE,
    error           TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL,
    sent_at         BIGINT,
    acked_at        BIGINT,
    UNIQUE (page_id, channel_id, step, round)
);
CREATE INDEX page_deliveries_channel ON page_deliveries(channel_id);
CREATE INDEX page_deliveries_due ON page_deliveries(status, next_attempt_at);

-- Runners --------------------------------------------------------------------

CREATE TABLE runner_tokens (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    labels     TEXT NOT NULL DEFAULT '{}',
    runner_id  TEXT REFERENCES runners(id) ON DELETE SET NULL,
    created_by TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,
    expires_at BIGINT NOT NULL,
    used_at    BIGINT
);

CREATE TABLE runner_calls (
    id          TEXT PRIMARY KEY,
    runner_id   TEXT NOT NULL REFERENCES runners(id) ON DELETE CASCADE,
    tool        TEXT NOT NULL,
    args        TEXT NOT NULL,
    status      TEXT NOT NULL,
    claimed_by  TEXT NOT NULL DEFAULT '',
    output      TEXT NOT NULL DEFAULT '',
    is_error    BOOLEAN NOT NULL DEFAULT FALSE,
    truncated   BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  BIGINT NOT NULL,
    deadline_at BIGINT NOT NULL,
    finished_at BIGINT
);
CREATE INDEX runner_calls_open ON runner_calls(status, runner_id);

-- Policy and tools -----------------------------------------------------------

CREATE TABLE policy_rules (
    id                TEXT PRIMARY KEY,
    position          INTEGER NOT NULL,
    name              TEXT NOT NULL,
    tools             TEXT NOT NULL DEFAULT '[]',
    classes           TEXT NOT NULL DEFAULT '[]',
    runners           TEXT NOT NULL DEFAULT '[]',
    components        TEXT NOT NULL DEFAULT '[]',
    args              TEXT NOT NULL DEFAULT '{}',
    effect            TEXT NOT NULL,
    autonomous_effect TEXT,
    max_per_incident  INTEGER,
    reason            TEXT NOT NULL DEFAULT '',
    enabled           BOOLEAN NOT NULL DEFAULT TRUE,
    managed           BOOLEAN NOT NULL DEFAULT FALSE,
    created_at        BIGINT NOT NULL,
    updated_at        BIGINT NOT NULL
);
CREATE INDEX policy_rules_position ON policy_rules(position);

CREATE TABLE responder_runs (
    id             TEXT PRIMARY KEY,
    incident_id    TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    engine         TEXT NOT NULL,
    model          TEXT NOT NULL,
    mode           TEXT NOT NULL,
    status         TEXT NOT NULL,
    session_id     TEXT NOT NULL DEFAULT '',
    session_host   TEXT NOT NULL DEFAULT '',
    token_hash     TEXT UNIQUE,
    attempt        INTEGER NOT NULL DEFAULT 0,
    failures       INTEGER NOT NULL DEFAULT 0,
    turns          INTEGER NOT NULL DEFAULT 0,
    actions        INTEGER NOT NULL DEFAULT 0,
    limits_reminded BOOLEAN NOT NULL DEFAULT FALSE,
    active_ms      BIGINT NOT NULL DEFAULT 0,
    input_tokens   BIGINT NOT NULL DEFAULT 0,
    output_tokens  BIGINT NOT NULL DEFAULT 0,
    cost_usd       DOUBLE PRECISION NOT NULL DEFAULT 0,
    error          TEXT NOT NULL DEFAULT '',
    next_at        BIGINT,
    created_at     BIGINT NOT NULL,
    started_at     BIGINT,
    ended_at       BIGINT,
    updated_at     BIGINT NOT NULL
);
CREATE INDEX responder_runs_incident ON responder_runs(incident_id, created_at);
CREATE UNIQUE INDEX responder_runs_live ON responder_runs(incident_id) WHERE ended_at IS NULL;

CREATE TABLE responder_messages (
    seq           {{serial}},
    id            TEXT NOT NULL UNIQUE,
    incident_id   TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    run_id        TEXT REFERENCES responder_runs(id) ON DELETE SET NULL,
    direction     TEXT NOT NULL,
    kind          TEXT NOT NULL,
    author_id     TEXT NOT NULL DEFAULT '',
    body          TEXT NOT NULL,
    ref_id        TEXT NOT NULL DEFAULT '',
    created_at    BIGINT NOT NULL,
    deliver_after BIGINT NOT NULL,
    delivered_at  BIGINT
);
CREATE INDEX responder_messages_incident ON responder_messages(incident_id, seq);
CREATE INDEX responder_messages_queue ON responder_messages(direction, delivered_at, deliver_after);

-- The API engine keeps its own conversation; Claude Code keeps its own files.
CREATE TABLE engine_transcripts (
    run_id     TEXT PRIMARY KEY REFERENCES responder_runs(id) ON DELETE CASCADE,
    messages   TEXT NOT NULL,
    updated_at BIGINT NOT NULL
);

CREATE TABLE tool_calls (
    id           TEXT PRIMARY KEY,
    incident_id  TEXT REFERENCES incidents(id) ON DELETE CASCADE,
    run_id       TEXT REFERENCES responder_runs(id) ON DELETE SET NULL,
    actor_kind   TEXT NOT NULL,
    actor_id     TEXT NOT NULL DEFAULT '',
    tool         TEXT NOT NULL,
    class        TEXT NOT NULL,
    args         TEXT NOT NULL,
    reason       TEXT NOT NULL DEFAULT '',
    runner_id    TEXT REFERENCES runners(id) ON DELETE SET NULL,
    decision     TEXT NOT NULL,
    decision_why TEXT NOT NULL DEFAULT '',
    rule_id      TEXT NOT NULL DEFAULT '',
    grant_id     TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL,
    ran          TEXT NOT NULL DEFAULT 'no' CHECK (ran IN ('yes','no','unknown')),
    output       TEXT NOT NULL DEFAULT '',
    is_error     BOOLEAN NOT NULL DEFAULT FALSE,
    requested_at BIGINT NOT NULL,
    expires_at   BIGINT,
    decided_at   BIGINT,
    decided_by   TEXT NOT NULL DEFAULT '',
    started_at   BIGINT,
    deadline_at  BIGINT,
    finished_at  BIGINT,
    server_version TEXT NOT NULL DEFAULT '' -- the tool server's settings when approval was asked for
);
CREATE INDEX tool_calls_incident ON tool_calls(incident_id, requested_at);
CREATE INDEX tool_calls_status ON tool_calls(status, expires_at);

CREATE TABLE grants (
    id          TEXT PRIMARY KEY,
    incident_id TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    tool        TEXT NOT NULL,
    runner_id   TEXT,
    args        TEXT NOT NULL DEFAULT '{}',
    created_by  TEXT NOT NULL,
    created_at  BIGINT NOT NULL,
    tool_version TEXT NOT NULL DEFAULT '' -- the server's settings or the script's class that was approved
);
CREATE INDEX grants_incident ON grants(incident_id);

CREATE TABLE questions (
    id          TEXT PRIMARY KEY,
    incident_id TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    run_id      TEXT REFERENCES responder_runs(id) ON DELETE SET NULL,
    body        TEXT NOT NULL,
    options     TEXT NOT NULL DEFAULT '[]',
    status      TEXT NOT NULL,
    answer      TEXT NOT NULL DEFAULT '',
    answered_by TEXT NOT NULL DEFAULT '',
    created_at  BIGINT NOT NULL,
    answered_at BIGINT
);
CREATE INDEX questions_incident ON questions(incident_id, created_at);
CREATE INDEX questions_status ON questions(status);

-- Knowledge ------------------------------------------------------------------

CREATE TABLE runbooks (
    id         TEXT PRIMARY KEY,
    slug       TEXT NOT NULL UNIQUE,
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,
    components TEXT NOT NULL DEFAULT '[]',
    checks     TEXT NOT NULL DEFAULT '[]',
    managed    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);

CREATE TABLE changes (
    id          TEXT PRIMARY KEY,
    kind        TEXT NOT NULL,
    title       TEXT NOT NULL,
    body        TEXT NOT NULL DEFAULT '',
    url         TEXT NOT NULL DEFAULT '',
    components  TEXT NOT NULL DEFAULT '[]',
    author      TEXT NOT NULL DEFAULT '',
    occurred_at BIGINT NOT NULL,
    created_at  BIGINT NOT NULL
);
CREATE INDEX changes_occurred ON changes(occurred_at);

CREATE TABLE mcp_servers (
    id          TEXT PRIMARY KEY,
    slug        TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL,
    url         TEXT NOT NULL,
    headers_enc TEXT NOT NULL DEFAULT '',
    class       TEXT NOT NULL DEFAULT 'write',
    read_tools  TEXT NOT NULL DEFAULT '[]',
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    managed     BOOLEAN NOT NULL DEFAULT FALSE,
    last_error  TEXT NOT NULL DEFAULT '',
    created_at  BIGINT NOT NULL,
    updated_at  BIGINT NOT NULL
);

-- Outside readers ------------------------------------------------------------

CREATE TABLE subscriptions (
    id           TEXT PRIMARY KEY,
    kind         TEXT NOT NULL,
    target       TEXT NOT NULL,
    secret_enc   TEXT NOT NULL DEFAULT '',
    token_hash   TEXT NOT NULL UNIQUE,
    components   TEXT NOT NULL DEFAULT '[]',
    internal     BOOLEAN NOT NULL DEFAULT FALSE,
    confirmed_at BIGINT,
    created_at   BIGINT NOT NULL,
    UNIQUE (kind, target)
);

-- Other choices made for an address that's already there. Each has a link of its own,
-- and replaces the subscription's components once it's confirmed.
CREATE TABLE subscription_confirmations (
    token_hash      TEXT PRIMARY KEY,
    subscription_id TEXT NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
    components      TEXT NOT NULL
);
CREATE INDEX subscription_confirmations_subscription ON subscription_confirmations (subscription_id);

CREATE TABLE notifications (
    id              TEXT PRIMARY KEY,
    subscription_id TEXT NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
    event_key       TEXT NOT NULL,
    payload         TEXT NOT NULL,
    status          TEXT NOT NULL,
    attempts        INTEGER NOT NULL DEFAULT 0,
    next_attempt_at BIGINT,
    error           TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL,
    sent_at         BIGINT,
    UNIQUE (subscription_id, event_key)
);
CREATE INDEX notifications_due ON notifications(status, next_attempt_at);

-- Plumbing -------------------------------------------------------------------

CREATE TABLE audit (
    seq         {{serial}},
    id          TEXT NOT NULL UNIQUE,
    actor_kind  TEXT NOT NULL,
    actor_id    TEXT NOT NULL DEFAULT '',
    action      TEXT NOT NULL,
    object_kind TEXT NOT NULL DEFAULT '',
    object_id   TEXT NOT NULL DEFAULT '',
    object_name TEXT NOT NULL DEFAULT '',
    data        TEXT NOT NULL DEFAULT '{}',
    created_at  BIGINT NOT NULL
);
CREATE INDEX audit_created ON audit(created_at);

CREATE TABLE events (
    seq         {{serial}},
    type        TEXT NOT NULL,
    incident_id TEXT NOT NULL DEFAULT '',
    object_id   TEXT NOT NULL DEFAULT '',
    data        TEXT NOT NULL DEFAULT '{}',
    created_at  BIGINT NOT NULL
);
CREATE INDEX events_created ON events(created_at);

-- How far each durable reader of events got.
CREATE TABLE cursors (
    name         TEXT PRIMARY KEY,
    seq          BIGINT NOT NULL,
    updated_at   BIGINT NOT NULL,
    attempted_at BIGINT,
    last_error   TEXT NOT NULL DEFAULT ''
);

CREATE TABLE leases (
    name       TEXT PRIMARY KEY,
    holder     TEXT NOT NULL,
    term       BIGINT NOT NULL,
    expires_at BIGINT NOT NULL
);

CREATE TABLE replicas (
    id           TEXT PRIMARY KEY,
    version      TEXT NOT NULL,
    started_at   BIGINT NOT NULL,
    last_seen_at BIGINT NOT NULL
);

CREATE TABLE static_page_stamps (
    path       TEXT PRIMARY KEY,
    digest     TEXT NOT NULL,
    stamped_at BIGINT NOT NULL
);
