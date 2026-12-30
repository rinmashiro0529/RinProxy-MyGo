package connection

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
)

const (
	LocalNodeID                  = "local"
	DefaultLocalBaseURL          = "http://127.0.0.1:8317"
	DefaultLocalNodeName         = "Local Relay Edge"
	NodeKindLocal                = "local"
	NodeKindRemote               = "remote"
	MigrationPhaseCommitted      = "committed"
	maxLegacyConnectionFileBytes = 64 << 10
)

type MigrateFaultPoint string

const (
	FaultBeforeJournalCommit MigrateFaultPoint = "beforeJournalCommit"
	FaultAfterJournalCommit  MigrateFaultPoint = "afterJournalCommit"
)

type MigrateOptions struct {
	Fault func(MigrateFaultPoint) error
}

type MigrationResult struct {
	Skipped          bool
	AlreadyCommitted bool
	InterruptedErase bool
	ImportID         string
	SourceDigest     string
	TargetNodeID     string
}

// DeriveNodeID computes a deterministic node ID for a canonical CPA server.
func DeriveNodeID(server domain.CPAServer) string {
	id := server.Identifier()
	if id == "" {
		return ""
	}
	if id == DefaultLocalBaseURL {
		return LocalNodeID
	}
	sum := sha256.Sum256([]byte(id))
	return "remote-" + hex.EncodeToString(sum[:])[:12]
}

func NodeManagementSecretRef(nodeID string) string {
	if strings.TrimSpace(nodeID) == "" {
		return ""
	}
	return "node:" + nodeID + ":mgmt"
}

func NodeInferenceSecretRef(nodeID string) string {
	if strings.TrimSpace(nodeID) == "" {
		return ""
	}
	return "node:" + nodeID + ":infer"
}

func deriveNodeDisplayName(server domain.CPAServer) string {
	id := server.Identifier()
	if id == DefaultLocalBaseURL {
		return DefaultLocalNodeName
	}
	if u, err := url.Parse(id); err == nil && strings.TrimSpace(u.Host) != "" {
		path := u.Path
		if decoded, decErr := url.PathUnescape(u.EscapedPath()); decErr == nil && decoded != "" {
			path = decoded
		}
		name := strings.TrimSpace(u.Host + path)
		if name != "" {
			return name
		}
	}
	if strings.TrimSpace(id) != "" {
		return id
	}
	return "Remote CPA Node"
}

type canonicalMigrationInput struct {
	Saved   string   `json:"saved"`
	Pending []string `json:"pending"`
}

func canonicalLegacyPreferencesBytes(p ports.ConnectionPreferences) ([]byte, error) {
	saved := strings.TrimSpace(p.Saved)
	if saved != "" {
		if srv, err := domain.NewCPAServer(saved); err == nil {
			saved = srv.Identifier()
		}
	}
	var pending []string
	for _, raw := range p.Pending {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if srv, err := domain.NewCPAServer(trimmed); err == nil {
			trimmed = srv.Identifier()
		}
		pending = append(pending, trimmed)
	}
	slices.Sort(pending)
	pending = slices.Compact(pending)
	if pending == nil {
		pending = []string{}
	}
	return json.Marshal(canonicalMigrationInput{
		Saved:   saved,
		Pending: pending,
	})
}

// ComputeMigrationImportID derives deterministic sha256(canonicalBytes + "\x00migrationV1") hex.
func ComputeMigrationImportID(canonicalBytes []byte) string {
	h := sha256.New()
	h.Write(canonicalBytes)
	h.Write([]byte("\x00migrationV1"))
	return hex.EncodeToString(h.Sum(nil))
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func archiveLegacyFile(filePath string) error {
	dst := filePath + ".migrated"
	if err := os.Rename(filePath, dst); err != nil {
		_ = os.Remove(dst)
		if retryErr := os.Rename(filePath, dst); retryErr != nil {
			return ports.ErrStorageUnavailable
		}
	}
	return nil
}

func MigrateLegacyConnectionFile(
	ctx context.Context,
	filePath string,
	chatStore *storage.ChatStore,
	vault ports.SecretStore,
) (MigrationResult, error) {
	return MigrateLegacyConnectionFileWithOptions(ctx, filePath, chatStore, vault, MigrateOptions{})
}

// MigrateLegacyConnectionFileWithOptions performs the journal-first idempotent
// legacy CPAQuota.connection.json migration into control_nodes and ports.NodeSecret.
func MigrateLegacyConnectionFileWithOptions(
	ctx context.Context,
	filePath string,
	chatStore *storage.ChatStore,
	vault ports.SecretStore,
	opts MigrateOptions,
) (MigrationResult, error) {
	if strings.TrimSpace(filePath) == "" {
		return MigrationResult{Skipped: true}, nil
	}
	if chatStore == nil || vault == nil {
		return MigrationResult{}, ports.ErrStorageUnavailable
	}

	f, err := os.Open(filePath)
	if os.IsNotExist(err) {
		return MigrationResult{Skipped: true}, nil
	}
	if err != nil {
		return MigrationResult{}, ports.ErrStorageUnavailable
	}
	rawBytes, readErr := io.ReadAll(io.LimitReader(f, maxLegacyConnectionFileBytes+1))
	closeErr := f.Close()
	if readErr != nil || closeErr != nil || len(rawBytes) > maxLegacyConnectionFileBytes {
		return MigrationResult{}, ports.ErrStorageUnavailable
	}

	var p ports.ConnectionPreferences
	if err := json.Unmarshal(rawBytes, &p); err != nil {
		return MigrationResult{}, ports.ErrStorageUnavailable
	}

	canonicalBytes, err := canonicalLegacyPreferencesBytes(p)
	if err != nil {
		return MigrationResult{}, ports.ErrStorageUnavailable
	}
	importID := ComputeMigrationImportID(canonicalBytes)
	sourceDigest := sha256Hex(rawBytes)

	// Step 2: Query control_migration_journal FIRST before ANY Vault write.
	journal, jErr := chatStore.GetControlMigrationJournal(ctx, importID)
	if jErr != nil && !errors.Is(jErr, storage.ErrNotFound) {
		return MigrationResult{}, jErr
	}
	if jErr == nil && journal.Phase == MigrationPhaseCommitted {
		if journal.TargetNodeID != "" {
			if _, verifyErr := chatStore.GetControlNode(ctx, journal.TargetNodeID); verifyErr != nil {
				return MigrationResult{}, verifyErr
			}
		}
		if err := archiveLegacyFile(filePath); err != nil {
			return MigrationResult{}, err
		}
		return MigrationResult{
			AlreadyCommitted: true,
			ImportID:         importID,
			SourceDigest:     sourceDigest,
			TargetNodeID:     journal.TargetNodeID,
		}, nil
	}

	hitFault := func(fp MigrateFaultPoint) error {
		if opts.Fault != nil {
			return opts.Fault(fp)
		}
		return nil
	}

	savedTrimmed := strings.TrimSpace(p.Saved)
	var nonEmptyPending []string
	for _, raw := range p.Pending {
		if t := strings.TrimSpace(raw); t != "" {
			nonEmptyPending = append(nonEmptyPending, t)
		}
	}

	// Step 3: Interrupted Erase State (Saved == "" && len(Pending) > 0).
	// Refuse to resurrect any pending entry; clean legacy Management/Inference slots.
	if savedTrimmed == "" && len(nonEmptyPending) > 0 {
		pendingServers := make([]domain.CPAServer, 0, len(nonEmptyPending))
		seen := make(map[string]bool, len(nonEmptyPending))
		for _, raw := range nonEmptyPending {
			srv, parseErr := domain.NewCPAServer(raw)
			if parseErr != nil {
				return MigrationResult{}, parseErr
			}
			if !seen[srv.Identifier()] {
				seen[srv.Identifier()] = true
				pendingServers = append(pendingServers, srv)
			}
		}
		for _, srv := range pendingServers {
			for _, ns := range []ports.Namespace{ports.Inference, ports.Management} {
				if delErr := vault.Delete(ns, srv.Identifier()); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
					return MigrationResult{}, delErr
				}
			}
		}
		if err := hitFault(FaultBeforeJournalCommit); err != nil {
			return MigrationResult{}, err
		}
		if err := chatStore.UpsertControlMigrationJournal(ctx, storage.ControlMigrationJournal{
			ImportID:     importID,
			SourceDigest: sourceDigest,
			TargetNodeID: "",
			Phase:        MigrationPhaseCommitted,
		}); err != nil {
			return MigrationResult{}, err
		}
		if err := hitFault(FaultAfterJournalCommit); err != nil {
			return MigrationResult{}, err
		}
		if err := archiveLegacyFile(filePath); err != nil {
			return MigrationResult{}, err
		}
		return MigrationResult{
			InterruptedErase: true,
			ImportID:         importID,
			SourceDigest:     sourceDigest,
			TargetNodeID:     "",
		}, nil
	}

	// Empty completed forget file (Saved == "" && len(Pending) == 0).
	if savedTrimmed == "" {
		if err := hitFault(FaultBeforeJournalCommit); err != nil {
			return MigrationResult{}, err
		}
		if err := chatStore.UpsertControlMigrationJournal(ctx, storage.ControlMigrationJournal{
			ImportID:     importID,
			SourceDigest: sourceDigest,
			TargetNodeID: "",
			Phase:        MigrationPhaseCommitted,
		}); err != nil {
			return MigrationResult{}, err
		}
		if err := hitFault(FaultAfterJournalCommit); err != nil {
			return MigrationResult{}, err
		}
		if err := archiveLegacyFile(filePath); err != nil {
			return MigrationResult{}, err
		}
		return MigrationResult{
			ImportID:     importID,
			SourceDigest: sourceDigest,
			TargetNodeID: "",
		}, nil
	}

	// Uncertain switch journal (Saved != "" && len(Pending) > 0): fail closed,
	// leaving CPAQuota.connection.json and original Vault slots 100% untouched.
	if len(nonEmptyPending) > 0 {
		return MigrationResult{}, ErrPending
	}

	// Step 4: First-Time Valid Saved Import.
	server, err := domain.NewCPAServer(savedTrimmed)
	if err != nil {
		return MigrationResult{}, err
	}
	nodeID := DeriveNodeID(server)
	if nodeID == "" {
		return MigrationResult{}, ports.ErrStorageUnavailable
	}

	mgmtSecret, err := vault.Get(ports.Management, server.Identifier())
	if errors.Is(err, ports.ErrNotFound) {
		mgmtSecret = nil
		err = nil
	}
	if err != nil {
		clear(mgmtSecret)
		return MigrationResult{}, err
	}
	defer clear(mgmtSecret)

	inferSecret, err := vault.Get(ports.Inference, server.Identifier())
	if errors.Is(err, ports.ErrNotFound) {
		inferSecret = nil
		err = nil
	}
	if err != nil {
		clear(inferSecret)
		return MigrationResult{}, err
	}
	defer clear(inferSecret)

	type undoSlot struct {
		ref      string
		hadPrior bool
		prior    []byte
	}
	var undo []undoSlot
	defer func() {
		for _, u := range undo {
			clear(u.prior)
		}
	}()
	rollbackNodeSecrets := func() {
		for i := len(undo) - 1; i >= 0; i-- {
			u := undo[i]
			if u.hadPrior {
				_ = vault.Put(ports.NodeSecret, u.ref, u.prior)
			} else {
				_ = vault.Delete(ports.NodeSecret, u.ref)
			}
		}
	}

	writeVerifiedNodeSecret := func(ref string, secret []byte) error {
		prior, getErr := vault.Get(ports.NodeSecret, ref)
		hadPrior := getErr == nil
		if getErr != nil && !errors.Is(getErr, ports.ErrNotFound) {
			clear(prior)
			return getErr
		}
		undo = append(undo, undoSlot{ref: ref, hadPrior: hadPrior, prior: prior})
		if putErr := vault.Put(ports.NodeSecret, ref, secret); putErr != nil {
			return putErr
		}
		readBack, verifyErr := vault.Get(ports.NodeSecret, ref)
		if verifyErr != nil {
			clear(readBack)
			return verifyErr
		}
		matched := bytes.Equal(readBack, secret)
		clear(readBack)
		if !matched {
			return ports.ErrStorageUnavailable
		}
		return nil
	}

	var mgmtRef, inferRef string
	if len(mgmtSecret) > 0 {
		mgmtRef = NodeManagementSecretRef(nodeID)
		if err := writeVerifiedNodeSecret(mgmtRef, mgmtSecret); err != nil {
			rollbackNodeSecrets()
			return MigrationResult{}, err
		}
	}
	if len(inferSecret) > 0 {
		inferRef = NodeInferenceSecretRef(nodeID)
		if err := writeVerifiedNodeSecret(inferRef, inferSecret); err != nil {
			rollbackNodeSecrets()
			return MigrationResult{}, err
		}
	}

	var existingNode storage.ControlNode
	hasExistingNode := false
	if got, getErr := chatStore.GetControlNode(ctx, nodeID); getErr == nil {
		existingNode = got
		hasExistingNode = true
	} else if !errors.Is(getErr, storage.ErrNotFound) {
		rollbackNodeSecrets()
		return MigrationResult{}, getErr
	}

	var node storage.ControlNode
	if nodeID == LocalNodeID {
		name := DefaultLocalNodeName
		serverVer := "builtin"
		var knownIPs []string
		var createdAt int64
		if hasExistingNode {
			if strings.TrimSpace(existingNode.Name) != "" {
				name = existingNode.Name
			}
			if existingNode.ServerVersion != "" {
				serverVer = existingNode.ServerVersion
			}
			knownIPs = existingNode.KnownIPs
			createdAt = existingNode.CreatedAt
		}
		node = storage.ControlNode{
			NodeID:              LocalNodeID,
			Name:                name,
			Kind:                NodeKindLocal,
			BaseURL:             server.Identifier(),
			ManagementSecretRef: mgmtRef,
			InferenceSecretRef:  inferRef,
			KnownIPs:            knownIPs,
			ServerVersion:       serverVer,
			Enabled:             true,
			ReadOnlyLock:        false,
			SortOrder:           0,
			CreatedAt:           createdAt,
		}
	} else {
		var knownIPs []string
		var serverVer string
		var createdAt int64
		sortOrder := int64(1)
		if hasExistingNode {
			knownIPs = existingNode.KnownIPs
			serverVer = existingNode.ServerVersion
			createdAt = existingNode.CreatedAt
			if existingNode.SortOrder > 0 {
				sortOrder = existingNode.SortOrder
			}
		}
		node = storage.ControlNode{
			NodeID:              nodeID,
			Name:                deriveNodeDisplayName(server),
			Kind:                NodeKindRemote,
			BaseURL:             server.Identifier(),
			ManagementSecretRef: mgmtRef,
			InferenceSecretRef:  inferRef,
			KnownIPs:            knownIPs,
			ServerVersion:       serverVer,
			Enabled:             true,
			ReadOnlyLock:        true,
			SortOrder:           sortOrder,
			CreatedAt:           createdAt,
		}
	}

	if err := hitFault(FaultBeforeJournalCommit); err != nil {
		rollbackNodeSecrets()
		return MigrationResult{}, err
	}
	if err := chatStore.UpsertControlNode(ctx, node); err != nil {
		rollbackNodeSecrets()
		return MigrationResult{}, err
	}
	if err := chatStore.UpsertControlMigrationJournal(ctx, storage.ControlMigrationJournal{
		ImportID:     importID,
		SourceDigest: sourceDigest,
		TargetNodeID: nodeID,
		Phase:        MigrationPhaseCommitted,
	}); err != nil {
		if !hasExistingNode {
			_ = chatStore.DeleteControlNode(ctx, nodeID)
		} else {
			_ = chatStore.UpsertControlNode(ctx, existingNode)
		}
		rollbackNodeSecrets()
		return MigrationResult{}, err
	}

	// Journal is now committed; never roll back DB or overwrite NodeSecret after this point.
	if err := hitFault(FaultAfterJournalCommit); err != nil {
		return MigrationResult{}, err
	}

	if _, err := chatStore.GetControlNode(ctx, nodeID); err != nil {
		return MigrationResult{}, err
	}
	if err := archiveLegacyFile(filePath); err != nil {
		return MigrationResult{}, err
	}

	return MigrationResult{
		ImportID:     importID,
		SourceDigest: sourceDigest,
		TargetNodeID: nodeID,
	}, nil
}
