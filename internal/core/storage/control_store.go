package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

type ControlNode struct {
	NodeID              string
	Name                string
	Kind                string
	BaseURL             string
	ManagementSecretRef string
	InferenceSecretRef  string
	KnownIPs            []string
	ServerVersion       string
	Enabled             bool
	ReadOnlyLock        bool
	SortOrder           int64
	CreatedAt           int64
	UpdatedAt           int64
}

type ControlVirtualKey struct {
	VirtualKeyID          string
	Name                  string
	Scope                 string
	KeyHash               string
	KeyHint               string
	PrimaryTier           string
	SpilloverPolicy       string
	BudgetLimitMicros     int64
	BudgetWindow          string
	FlightRecorderEnabled bool
	AllowedModels         []string
	Enabled               bool
	CreatedAt             int64
	UpdatedAt             int64
}

type ControlRoutingRule struct {
	RuleID          string
	Name            string
	Priority        int64
	MatchScope      string
	MatchProtocol   string
	MatchModelGlob  string
	TargetNodeID    string
	TargetProvider  string
	TargetModel     string
	BillingTier     string
	SpilloverPolicy string
	FallbackChain   []string
	Enabled         bool
	CreatedAt       int64
	UpdatedAt       int64
}

type ControlDesiredChange struct {
	ChangeID          string
	NodeID            string
	PlanHash          string
	IntentKind        string
	PayloadJSON       string
	Phase             string
	RuntimeEvidence   string
	PersistedEvidence string
	ErrorCode         string
	CreatedAt         int64
	UpdatedAt         int64
}

type ControlMigrationJournal struct {
	ImportID     string
	SourceDigest string
	TargetNodeID string
	Phase        string
	CreatedAt    int64
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func encodeStringSliceJSON(items []string) (string, error) {
	if len(items) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(items)
	return string(b), err
}

func decodeStringSliceJSON(raw string) ([]string, error) {
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

const controlNodeFields = `node_id,name,kind,base_url,management_secret_ref,inference_secret_ref,known_ips_json,server_version,enabled,read_only_lock,sort_order,created_at,updated_at`

func scanControlNode(r scanner) (n ControlNode, err error) {
	var ipsRaw string
	var enabled, roLock int
	err = lookup(r.Scan(
		&n.NodeID, &n.Name, &n.Kind, &n.BaseURL, &n.ManagementSecretRef, &n.InferenceSecretRef,
		&ipsRaw, &n.ServerVersion, &enabled, &roLock, &n.SortOrder, &n.CreatedAt, &n.UpdatedAt,
	))
	if err != nil {
		return
	}
	n.Enabled = enabled != 0
	n.ReadOnlyLock = roLock != 0
	n.KnownIPs, err = decodeStringSliceJSON(ipsRaw)
	return
}

func (s *ChatStore) GetControlNode(ctx context.Context, nodeID string) (n ControlNode, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var e error
		n, e = scanControlNode(q.QueryRowContext(ctx, "SELECT "+controlNodeFields+" FROM control_nodes WHERE node_id=?", nodeID))
		return e
	})
	return
}

func (s *ChatStore) ListControlNodes(ctx context.Context) (out []ControlNode, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		rows, e := q.QueryContext(ctx, "SELECT "+controlNodeFields+" FROM control_nodes ORDER BY CASE WHEN node_id='local' THEN 0 ELSE 1 END, sort_order ASC, node_id ASC")
		if e != nil {
			return e
		}
		out, e = collect(rows, func(r *sql.Rows) (ControlNode, error) { return scanControlNode(r) })
		return e
	})
	return
}

func (s *ChatStore) UpsertControlNode(ctx context.Context, n ControlNode) error {
	if strings.TrimSpace(n.NodeID) == "" || strings.TrimSpace(n.Name) == "" {
		return ErrInvalid
	}
	if n.NodeID == "local" && n.Kind != "local" {
		return ErrInvalid
	}
	ipsJSON, err := encodeStringSliceJSON(n.KnownIPs)
	if err != nil {
		return err
	}
	at := now()
	if n.CreatedAt == 0 {
		n.CreatedAt = at
	}
	if n.UpdatedAt == 0 {
		n.UpdatedAt = at
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO control_nodes(`+controlNodeFields+`)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(node_id) DO UPDATE SET
				name=excluded.name,
				kind=excluded.kind,
				base_url=excluded.base_url,
				management_secret_ref=excluded.management_secret_ref,
				inference_secret_ref=excluded.inference_secret_ref,
				known_ips_json=excluded.known_ips_json,
				server_version=excluded.server_version,
				enabled=excluded.enabled,
				read_only_lock=excluded.read_only_lock,
				sort_order=excluded.sort_order,
				updated_at=excluded.updated_at`,
			n.NodeID, n.Name, n.Kind, n.BaseURL, n.ManagementSecretRef, n.InferenceSecretRef,
			ipsJSON, n.ServerVersion, boolInt(n.Enabled), boolInt(n.ReadOnlyLock), n.SortOrder, n.CreatedAt, n.UpdatedAt,
		)
		return err
	})
}

func (s *ChatStore) UpdateControlNodeKnownIPs(ctx context.Context, nodeID string, ips []string) error {
	ipsJSON, err := encodeStringSliceJSON(ips)
	if err != nil {
		return err
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var found string
		return lookup(tx.QueryRowContext(ctx, "UPDATE control_nodes SET known_ips_json=?, updated_at=? WHERE node_id=? RETURNING node_id", ipsJSON, now(), nodeID).Scan(&found))
	})
}

func (s *ChatStore) DeleteControlNode(ctx context.Context, nodeID string) error {
	if nodeID == "" || nodeID == "local" {
		return ErrInvalid
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var deleted string
		return lookup(tx.QueryRowContext(ctx, "DELETE FROM control_nodes WHERE node_id=? RETURNING node_id", nodeID).Scan(&deleted))
	})
}

const controlVirtualKeyFields = `virtual_key_id,name,scope,key_hash,key_hint,primary_tier,spillover_policy,budget_limit_micros,budget_window,flight_recorder_enabled,allowed_models_json,enabled,created_at,updated_at`

func scanControlVirtualKey(r scanner) (vk ControlVirtualKey, err error) {
	var modelsRaw string
	var frEnabled, enabled int
	err = lookup(r.Scan(
		&vk.VirtualKeyID, &vk.Name, &vk.Scope, &vk.KeyHash, &vk.KeyHint,
		&vk.PrimaryTier, &vk.SpilloverPolicy, &vk.BudgetLimitMicros, &vk.BudgetWindow,
		&frEnabled, &modelsRaw, &enabled, &vk.CreatedAt, &vk.UpdatedAt,
	))
	if err != nil {
		return
	}
	vk.FlightRecorderEnabled = frEnabled != 0
	vk.Enabled = enabled != 0
	vk.AllowedModels, err = decodeStringSliceJSON(modelsRaw)
	return
}

func (s *ChatStore) GetControlVirtualKey(ctx context.Context, virtualKeyID string) (vk ControlVirtualKey, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var e error
		vk, e = scanControlVirtualKey(q.QueryRowContext(ctx, "SELECT "+controlVirtualKeyFields+" FROM control_virtual_keys WHERE virtual_key_id=?", virtualKeyID))
		return e
	})
	return
}

func (s *ChatStore) GetControlVirtualKeyByHash(ctx context.Context, keyHash string) (vk ControlVirtualKey, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var e error
		vk, e = scanControlVirtualKey(q.QueryRowContext(ctx, "SELECT "+controlVirtualKeyFields+" FROM control_virtual_keys WHERE key_hash=?", keyHash))
		return e
	})
	return
}

func (s *ChatStore) ListControlVirtualKeys(ctx context.Context) (out []ControlVirtualKey, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		rows, e := q.QueryContext(ctx, "SELECT "+controlVirtualKeyFields+" FROM control_virtual_keys ORDER BY created_at ASC, virtual_key_id ASC")
		if e != nil {
			return e
		}
		out, e = collect(rows, func(r *sql.Rows) (ControlVirtualKey, error) { return scanControlVirtualKey(r) })
		return e
	})
	return
}

func (s *ChatStore) UpsertControlVirtualKey(ctx context.Context, vk ControlVirtualKey) error {
	if vk.Scope == "" {
		vk.Scope = "default"
	}
	if vk.PrimaryTier == "" {
		vk.PrimaryTier = "tier0_subscription"
	}
	if vk.SpilloverPolicy == "" {
		vk.SpilloverPolicy = "fail_closed"
	}
	if vk.BudgetWindow == "" {
		vk.BudgetWindow = "daily"
	}
	modelsJSON, err := encodeStringSliceJSON(vk.AllowedModels)
	if err != nil {
		return err
	}
	at := now()
	if vk.CreatedAt == 0 {
		vk.CreatedAt = at
	}
	if vk.UpdatedAt == 0 {
		vk.UpdatedAt = at
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO control_virtual_keys(`+controlVirtualKeyFields+`)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(virtual_key_id) DO UPDATE SET
				name=excluded.name,
				scope=excluded.scope,
				key_hash=excluded.key_hash,
				key_hint=excluded.key_hint,
				primary_tier=excluded.primary_tier,
				spillover_policy=excluded.spillover_policy,
				budget_limit_micros=excluded.budget_limit_micros,
				budget_window=excluded.budget_window,
				flight_recorder_enabled=excluded.flight_recorder_enabled,
				allowed_models_json=excluded.allowed_models_json,
				enabled=excluded.enabled,
				updated_at=excluded.updated_at`,
			vk.VirtualKeyID, vk.Name, vk.Scope, vk.KeyHash, vk.KeyHint,
			vk.PrimaryTier, vk.SpilloverPolicy, vk.BudgetLimitMicros, vk.BudgetWindow,
			boolInt(vk.FlightRecorderEnabled), modelsJSON, boolInt(vk.Enabled), vk.CreatedAt, vk.UpdatedAt,
		)
		return err
	})
}

func (s *ChatStore) DeleteControlVirtualKey(ctx context.Context, virtualKeyID string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var deleted string
		return lookup(tx.QueryRowContext(ctx, "DELETE FROM control_virtual_keys WHERE virtual_key_id=? RETURNING virtual_key_id", virtualKeyID).Scan(&deleted))
	})
}

const controlRoutingRuleFields = `rule_id,name,priority,match_scope,match_protocol,match_model_glob,target_node_id,target_provider,target_model,billing_tier,spillover_policy,fallback_chain_json,enabled,created_at,updated_at`

func scanControlRoutingRule(r scanner) (rule ControlRoutingRule, err error) {
	var chainRaw string
	var enabled int
	err = lookup(r.Scan(
		&rule.RuleID, &rule.Name, &rule.Priority, &rule.MatchScope, &rule.MatchProtocol, &rule.MatchModelGlob,
		&rule.TargetNodeID, &rule.TargetProvider, &rule.TargetModel, &rule.BillingTier, &rule.SpilloverPolicy,
		&chainRaw, &enabled, &rule.CreatedAt, &rule.UpdatedAt,
	))
	if err != nil {
		return
	}
	rule.Enabled = enabled != 0
	rule.FallbackChain, err = decodeStringSliceJSON(chainRaw)
	return
}

func (s *ChatStore) GetControlRoutingRule(ctx context.Context, ruleID string) (rule ControlRoutingRule, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var e error
		rule, e = scanControlRoutingRule(q.QueryRowContext(ctx, "SELECT "+controlRoutingRuleFields+" FROM control_routing_rules WHERE rule_id=?", ruleID))
		return e
	})
	return
}

func (s *ChatStore) ListControlRoutingRules(ctx context.Context) (out []ControlRoutingRule, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		rows, e := q.QueryContext(ctx, "SELECT "+controlRoutingRuleFields+" FROM control_routing_rules ORDER BY priority ASC, rule_id ASC")
		if e != nil {
			return e
		}
		out, e = collect(rows, func(r *sql.Rows) (ControlRoutingRule, error) { return scanControlRoutingRule(r) })
		return e
	})
	return
}

func (s *ChatStore) UpsertControlRoutingRule(ctx context.Context, rule ControlRoutingRule) error {
	if rule.MatchScope == "" {
		rule.MatchScope = "*"
	}
	if rule.MatchProtocol == "" {
		rule.MatchProtocol = "*"
	}
	if rule.MatchModelGlob == "" {
		rule.MatchModelGlob = "*"
	}
	if rule.BillingTier == "" {
		rule.BillingTier = "tier0_subscription"
	}
	if rule.SpilloverPolicy == "" {
		rule.SpilloverPolicy = "fail_closed"
	}
	chainJSON, err := encodeStringSliceJSON(rule.FallbackChain)
	if err != nil {
		return err
	}
	at := now()
	if rule.CreatedAt == 0 {
		rule.CreatedAt = at
	}
	if rule.UpdatedAt == 0 {
		rule.UpdatedAt = at
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO control_routing_rules(`+controlRoutingRuleFields+`)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(rule_id) DO UPDATE SET
				name=excluded.name,
				priority=excluded.priority,
				match_scope=excluded.match_scope,
				match_protocol=excluded.match_protocol,
				match_model_glob=excluded.match_model_glob,
				target_node_id=excluded.target_node_id,
				target_provider=excluded.target_provider,
				target_model=excluded.target_model,
				billing_tier=excluded.billing_tier,
				spillover_policy=excluded.spillover_policy,
				fallback_chain_json=excluded.fallback_chain_json,
				enabled=excluded.enabled,
				updated_at=excluded.updated_at`,
			rule.RuleID, rule.Name, rule.Priority, rule.MatchScope, rule.MatchProtocol, rule.MatchModelGlob,
			rule.TargetNodeID, rule.TargetProvider, rule.TargetModel, rule.BillingTier, rule.SpilloverPolicy,
			chainJSON, boolInt(rule.Enabled), rule.CreatedAt, rule.UpdatedAt,
		)
		return err
	})
}

func (s *ChatStore) DeleteControlRoutingRule(ctx context.Context, ruleID string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var deleted string
		return lookup(tx.QueryRowContext(ctx, "DELETE FROM control_routing_rules WHERE rule_id=? RETURNING rule_id", ruleID).Scan(&deleted))
	})
}

const controlDesiredChangeFields = `change_id,node_id,plan_hash,intent_kind,payload_json,phase,runtime_evidence,persisted_evidence,error_code,created_at,updated_at`

func scanControlDesiredChange(r scanner) (ch ControlDesiredChange, err error) {
	err = lookup(r.Scan(
		&ch.ChangeID, &ch.NodeID, &ch.PlanHash, &ch.IntentKind, &ch.PayloadJSON,
		&ch.Phase, &ch.RuntimeEvidence, &ch.PersistedEvidence, &ch.ErrorCode,
		&ch.CreatedAt, &ch.UpdatedAt,
	))
	return
}

func (s *ChatStore) GetControlDesiredChange(ctx context.Context, changeID string) (ch ControlDesiredChange, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var e error
		ch, e = scanControlDesiredChange(q.QueryRowContext(ctx, "SELECT "+controlDesiredChangeFields+" FROM control_desired_changes WHERE change_id=?", changeID))
		return e
	})
	return
}

func (s *ChatStore) ListControlDesiredChanges(ctx context.Context, nodeID string) (out []ControlDesiredChange, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var rows *sql.Rows
		var e error
		if nodeID == "" {
			rows, e = q.QueryContext(ctx, "SELECT "+controlDesiredChangeFields+" FROM control_desired_changes ORDER BY created_at DESC, change_id ASC")
		} else {
			rows, e = q.QueryContext(ctx, "SELECT "+controlDesiredChangeFields+" FROM control_desired_changes WHERE node_id=? ORDER BY created_at DESC, change_id ASC", nodeID)
		}
		if e != nil {
			return e
		}
		out, e = collect(rows, func(r *sql.Rows) (ControlDesiredChange, error) { return scanControlDesiredChange(r) })
		return e
	})
	return
}

func (s *ChatStore) UpsertControlDesiredChange(ctx context.Context, ch ControlDesiredChange) error {
	if ch.PayloadJSON == "" {
		ch.PayloadJSON = "{}"
	}
	if ch.RuntimeEvidence == "" {
		ch.RuntimeEvidence = "unverified"
	}
	if ch.PersistedEvidence == "" {
		ch.PersistedEvidence = "unverified"
	}
	at := now()
	if ch.CreatedAt == 0 {
		ch.CreatedAt = at
	}
	if ch.UpdatedAt == 0 {
		ch.UpdatedAt = at
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO control_desired_changes(`+controlDesiredChangeFields+`)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(change_id) DO UPDATE SET
				node_id=excluded.node_id,
				plan_hash=excluded.plan_hash,
				intent_kind=excluded.intent_kind,
				payload_json=excluded.payload_json,
				phase=excluded.phase,
				runtime_evidence=excluded.runtime_evidence,
				persisted_evidence=excluded.persisted_evidence,
				error_code=excluded.error_code,
				updated_at=excluded.updated_at`,
			ch.ChangeID, ch.NodeID, ch.PlanHash, ch.IntentKind, ch.PayloadJSON,
			ch.Phase, ch.RuntimeEvidence, ch.PersistedEvidence, ch.ErrorCode,
			ch.CreatedAt, ch.UpdatedAt,
		)
		return err
	})
}

func (s *ChatStore) UpdateControlDesiredChangeEvidence(ctx context.Context, changeID, phase, runtimeEvidence, persistedEvidence, errorCode string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var found string
		return lookup(tx.QueryRowContext(ctx, `UPDATE control_desired_changes
			SET phase=?, runtime_evidence=?, persisted_evidence=?, error_code=?, updated_at=?
			WHERE change_id=? RETURNING change_id`,
			phase, runtimeEvidence, persistedEvidence, errorCode, now(), changeID).Scan(&found))
	})
}

func (s *ChatStore) DeleteControlDesiredChange(ctx context.Context, changeID string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var deleted string
		return lookup(tx.QueryRowContext(ctx, "DELETE FROM control_desired_changes WHERE change_id=? RETURNING change_id", changeID).Scan(&deleted))
	})
}

const controlMigrationJournalFields = `import_id,source_digest,target_node_id,phase,created_at`

func scanControlMigrationJournal(r scanner) (j ControlMigrationJournal, err error) {
	err = lookup(r.Scan(&j.ImportID, &j.SourceDigest, &j.TargetNodeID, &j.Phase, &j.CreatedAt))
	return
}

func (s *ChatStore) GetControlMigrationJournal(ctx context.Context, importID string) (j ControlMigrationJournal, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var e error
		j, e = scanControlMigrationJournal(q.QueryRowContext(ctx, "SELECT "+controlMigrationJournalFields+" FROM control_migration_journal WHERE import_id=?", importID))
		return e
	})
	return
}

func (s *ChatStore) ListControlMigrationJournals(ctx context.Context) (out []ControlMigrationJournal, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		rows, e := q.QueryContext(ctx, "SELECT "+controlMigrationJournalFields+" FROM control_migration_journal ORDER BY created_at ASC, import_id ASC")
		if e != nil {
			return e
		}
		out, e = collect(rows, func(r *sql.Rows) (ControlMigrationJournal, error) { return scanControlMigrationJournal(r) })
		return e
	})
	return
}

func (s *ChatStore) UpsertControlMigrationJournal(ctx context.Context, j ControlMigrationJournal) error {
	if strings.TrimSpace(j.ImportID) == "" || strings.TrimSpace(j.Phase) == "" {
		return ErrInvalid
	}
	if j.CreatedAt == 0 {
		j.CreatedAt = now()
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO control_migration_journal(`+controlMigrationJournalFields+`)
			VALUES(?,?,?,?,?)
			ON CONFLICT(import_id) DO UPDATE SET
				source_digest=excluded.source_digest,
				target_node_id=excluded.target_node_id,
				phase=excluded.phase`,
			j.ImportID, j.SourceDigest, j.TargetNodeID, j.Phase, j.CreatedAt,
		)
		return err
	})
}
