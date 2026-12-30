package flight_recorder

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"

	_ "modernc.org/sqlite"
)

// stdlibTestAEAD implements ports.AEADCipher using pure Go stdlib AES-256-GCM
// so internal/core tests never import internal/platform or golang.org/x/crypto.
type stdlibTestAEAD struct {
	mu           sync.Mutex
	available    bool
	curGen       uint64
	shreddedUpTo uint64
	keys         map[uint64][]byte
}

func newStdlibTestAEAD(available bool) *stdlibTestAEAD {
	c := &stdlibTestAEAD{
		available: available,
		keys:      make(map[uint64][]byte),
	}
	if available {
		k := make([]byte, 32)
		if _, err := rand.Read(k); err != nil {
			panic(err)
		}
		c.curGen = 1
		c.keys[1] = k
	}
	return c
}

func (c *stdlibTestAEAD) Available() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.available
}

func (c *stdlibTestAEAD) CurrentGeneration() (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.available {
		return 0, ports.ErrAEADUnavailable
	}
	return c.curGen, nil
}

func (c *stdlibTestAEAD) Seal(aad ports.AEADRecordAAD, plaintext []byte) (uint64, []byte, error) {
	aadBytes, err := aad.CanonicalBytes()
	if err != nil {
		return 0, nil, err
	}
	c.mu.Lock()
	if !c.available {
		c.mu.Unlock()
		return 0, nil, ports.ErrAEADUnavailable
	}
	gen := c.curGen
	key := append([]byte(nil), c.keys[gen]...)
	c.mu.Unlock()
	defer clear(key)

	blk, err := aes.NewCipher(key)
	if err != nil {
		return 0, nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return 0, nil, err
	}
	nonce := make([]byte, gcm.NonceSize(), gcm.NonceSize()+len(plaintext)+gcm.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return 0, nil, err
	}
	return gen, gcm.Seal(nonce, nonce, plaintext, aadBytes), nil
}

func (c *stdlibTestAEAD) Open(generation uint64, aad ports.AEADRecordAAD, ciphertext []byte) ([]byte, error) {
	aadBytes, err := aad.CanonicalBytes()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if !c.available {
		c.mu.Unlock()
		return nil, ports.ErrAEADUnavailable
	}
	if generation <= c.shreddedUpTo {
		c.mu.Unlock()
		return nil, ports.ErrAEADKeyShredded
	}
	rawKey, ok := c.keys[generation]
	if !ok {
		cur := c.curGen
		c.mu.Unlock()
		if generation <= cur {
			return nil, ports.ErrAEADKeyShredded
		}
		return nil, ports.ErrDecryptFailed
	}
	key := append([]byte(nil), rawKey...)
	c.mu.Unlock()
	defer clear(key)

	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, ports.ErrDecryptFailed
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, ports.ErrDecryptFailed
	}
	if len(ciphertext) < gcm.NonceSize()+gcm.Overhead() {
		return nil, ports.ErrDecryptFailed
	}
	plain, err := gcm.Open(nil, ciphertext[:gcm.NonceSize()], ciphertext[gcm.NonceSize():], aadBytes)
	if err != nil {
		return nil, ports.ErrDecryptFailed
	}
	return plain, nil
}

func (c *stdlibTestAEAD) RotateAndDestroyOldKey(upToGeneration uint64) (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.available {
		return 0, ports.ErrAEADUnavailable
	}
	for g, k := range c.keys {
		if g <= upToGeneration {
			clear(k)
			delete(c.keys, g)
		}
	}
	base := c.curGen
	if upToGeneration > base {
		base = upToGeneration
	}
	newGen := base + 1
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return 0, ports.ErrShredIncomplete
	}
	c.keys[newGen] = k
	c.curGen = newGen
	if upToGeneration > c.shreddedUpTo {
		c.shreddedUpTo = upToGeneration
	}
	return newGen, nil
}

func openSharedTelemetrySQLite(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	slash := filepath.ToSlash(abs)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	q := url.Values{
		"mode":    {"rwc"},
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "journal_mode(WAL)", "synchronous(NORMAL)"},
	}
	u := url.URL{Scheme: "file", Path: slash, RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	return db
}

const sharedLedgerDDL = `
CREATE TABLE IF NOT EXISTS telemetry_ledger (
	request_id TEXT NOT NULL,
	attempt_no INTEGER NOT NULL,
	virtual_key_id TEXT NOT NULL,
	billing_tier TEXT NOT NULL,
	cost_total_micros INTEGER NOT NULL,
	created_at_ms INTEGER NOT NULL,
	PRIMARY KEY (request_id, attempt_no)
) STRICT;
`

func TestT15_TornAEADSkipAndSharedDBLedgerInterleavedCryptoShredRecovery(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "telemetry.db")
	db := openSharedTelemetrySQLite(t, dbPath)
	defer db.Close()

	if _, err := db.ExecContext(ctx, sharedLedgerDDL); err != nil {
		t.Fatal(err)
	}
	sqlStore, err := NewSQLPersistence(ctx, db)
	if err != nil {
		t.Fatal(err)
	}

	aead := newStdlibTestAEAD(true)
	rec, err := New(ctx, Config{
		Persistence: sqlStore,
		Cipher:      aead,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Part 1: Verify AEAD torn/tampered/corrupt frames are automatically skipped without crashing.
	for i := 1; i <= 3; i++ {
		enq := rec.Enqueue(CaptureEvent{
			RequestID:    fmt.Sprintf("req-valid-%d", i),
			VirtualKeyID: "vk-local",
			Protocol:     ports.ProtocolOpenAIChat,
			Model:        "gpt-5",
			StatusCode:   200,
			RequestBody:  []byte(fmt.Sprintf(`{"model":"gpt-5","turn":%d}`, i)),
		})
		if !enq.Accepted {
			t.Fatalf("expected record %d to be accepted", i)
		}
	}
	if err := rec.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	validRows, err := sqlStore.ListRecords(ctx, 0)
	if err != nil || len(validRows) != 3 {
		t.Fatalf("expected 3 stored rows, got %d (%v)", len(validRows), err)
	}
	gen1Captured := validRows[0]

	// Inject 4 corrupted frames directly into flight_records:
	// (a) Truncated 7-byte torn frame
	// (b) Bit-flipped AEAD authentication tag
	// (c) Tampered AAD column (virtual_key_id altered)
	// (d) Valid AEAD seal over corrupt flate bytes
	flippedCT := append([]byte(nil), gen1Captured.Ciphertext...)
	flippedCT[len(flippedCT)-1] ^= 0x55

	corruptFlateAAD := ports.AEADRecordAAD{
		RequestID:     "req-corrupt-flate",
		VirtualKeyID:  "vk-local",
		DEKGeneration: 1,
		ExpiresAtMs:   gen1Captured.ExpiresAtMs,
	}
	_, corruptFlateCT, err := aead.Seal(corruptFlateAAD, []byte{0xff, 0x00, 0xfe, 0x01, 0x99})
	if err != nil {
		t.Fatal(err)
	}

	corruptFrames := []StoredRecord{
		{
			RequestID:       "req-torn-short",
			VirtualKeyID:    "vk-local",
			DEKGeneration:   1,
			CreatedAtMs:     gen1Captured.CreatedAtMs,
			ExpiresAtMs:     gen1Captured.ExpiresAtMs,
			CiphertextBytes: 7,
			Ciphertext:      []byte("torn123"),
		},
		{
			RequestID:       gen1Captured.RequestID,
			VirtualKeyID:    gen1Captured.VirtualKeyID,
			DEKGeneration:   gen1Captured.DEKGeneration,
			CreatedAtMs:     gen1Captured.CreatedAtMs,
			ExpiresAtMs:     gen1Captured.ExpiresAtMs,
			CiphertextBytes: int64(len(flippedCT)),
			Ciphertext:      flippedCT,
		},
		{
			RequestID:       gen1Captured.RequestID,
			VirtualKeyID:    "vk-tampered-aad",
			DEKGeneration:   gen1Captured.DEKGeneration,
			CreatedAtMs:     gen1Captured.CreatedAtMs,
			ExpiresAtMs:     gen1Captured.ExpiresAtMs,
			CiphertextBytes: int64(len(gen1Captured.Ciphertext)),
			Ciphertext:      gen1Captured.Ciphertext,
		},
		{
			RequestID:       corruptFlateAAD.RequestID,
			VirtualKeyID:    corruptFlateAAD.VirtualKeyID,
			DEKGeneration:   1,
			CreatedAtMs:     gen1Captured.CreatedAtMs,
			ExpiresAtMs:     corruptFlateAAD.ExpiresAtMs,
			CiphertextBytes: int64(len(corruptFlateCT)),
			Ciphertext:      corruptFlateCT,
		},
	}
	if err := sqlStore.AppendAndPrune(ctx, corruptFrames, time.Now().UnixMilli(), DefaultMaxCiphertextBytes); err != nil {
		t.Fatal(err)
	}

	decrypted, stats, err := rec.ReadRecords(ctx, 0)
	if err != nil {
		t.Fatalf("ReadRecords should skip torn frames cleanly, got err=%v", err)
	}
	if len(decrypted) != 3 || stats.Decrypted != 3 || stats.SkippedCorrupt != 4 {
		t.Fatalf("unexpected ReadRecords result: len=%d stats=%+v", len(decrypted), stats)
	}
	_ = rec.Close()

	// Part 2: Interleave telemetry_ledger batch commits with CryptoShred + mid-shred crash fault injection + restart recovery!
	var (
		ledgerInserted atomic.Int64
		stopLedger     = make(chan struct{})
		ledgerWG       sync.WaitGroup
		ledgerErr      atomic.Value
	)

	insertLedgerBatch := func(batchID, count int) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		for i := range count {
			reqID := fmt.Sprintf("ledger-b%d-r%d", batchID, i)
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO telemetry_ledger(request_id, attempt_no, virtual_key_id, billing_tier, cost_total_micros, created_at_ms)
				 VALUES (?, 1, 'vk-metered', 'tier1_metered', 1250, ?)`,
				reqID, time.Now().UnixMilli(),
			); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		ledgerInserted.Add(int64(count))
		return nil
	}

	// Pre-populate initial ledger batches before shred.
	for b := 1; b <= 5; b++ {
		if err := insertLedgerBatch(b, 10); err != nil {
			t.Fatalf("pre-shred ledger batch %d failed: %v", b, err)
		}
	}

	// Crash injection A: Crash right after Step 1 ('shredding' tombstone persisted), while ledger writer runs concurrently.
	recCrash1, err := New(ctx, Config{
		Persistence: sqlStore,
		Cipher:      aead,
		FaultHook: func(step ShredFaultStep) error {
			if step == FaultAfterTombstone {
				return errors.New("simulated_power_loss_after_tombstone")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ledgerWG.Add(1)
	go func() {
		defer ledgerWG.Done()
		batchNo := 100
		for {
			select {
			case <-stopLedger:
				return
			default:
				batchNo++
				if err := insertLedgerBatch(batchNo, 5); err != nil {
					ledgerErr.Store(err)
					return
				}
				time.Sleep(time.Millisecond)
			}
		}
	}()

	if err := recCrash1.CryptoShred(ctx); err == nil {
		t.Fatal("expected FaultAfterTombstone simulated crash error")
	}
	_ = recCrash1.Close()

	metaAfterCrash1, err := sqlStore.LoadMeta(ctx)
	if err != nil || metaAfterCrash1.Status != MetaStatusShredding || metaAfterCrash1.TargetDEKGen < 1 {
		t.Fatalf("expected persistent 'shredding' tombstone after crash 1, got %+v (%v)", metaAfterCrash1, err)
	}

	// Crash injection B: Next boot attempts recovery or second shred and crashes right after Step 2 (Vault key destroyed, SQL rows still on disk!).
	// Simulate crash after key destruction by injecting FaultAfterKeyDestroy during CryptoShred.
	// First let startup complete crash 1 cleanly, write a gen-2 record, then crash at FaultAfterKeyDestroy!
	recMid, err := New(ctx, Config{
		Persistence: sqlStore,
		Cipher:      aead,
		FaultHook: func(step ShredFaultStep) error {
			if step == FaultAfterKeyDestroy {
				return errors.New("simulated_crash_after_key_destroy")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("startup recovery from crash 1 failed: %v", err)
	}
	recMid.Enqueue(CaptureEvent{
		RequestID:    "req-gen2-ephemeral",
		VirtualKeyID: "vk-local",
		Model:        "gpt-5",
		RequestBody:  []byte(`{"model":"gpt-5","gen":2}`),
	})
	if err := recMid.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	gen2Rows, err := sqlStore.ListRecords(ctx, 0)
	if err != nil || len(gen2Rows) != 1 {
		t.Fatalf("expected 1 gen-2 row before second shred, got %d (%v)", len(gen2Rows), err)
	}
	gen2Captured := gen2Rows[0]

	if err := recMid.CryptoShred(ctx); err == nil {
		t.Fatal("expected FaultAfterKeyDestroy simulated crash error")
	}
	_ = recMid.Close()

	// Now restart cleanly without fault hook: New() MUST idempotently finish the interrupted shred!
	recRecovered, err := New(ctx, Config{
		Persistence: sqlStore,
		Cipher:      aead,
	})
	if err != nil {
		t.Fatalf("idempotent startup recovery after FaultAfterKeyDestroy failed: %v", err)
	}
	defer recRecovered.Close()

	close(stopLedger)
	ledgerWG.Wait()
	if v := ledgerErr.Load(); v != nil {
		t.Fatalf("interleaved ledger writer failed during CryptoShred: %v", v)
	}

	metaClean, err := sqlStore.LoadMeta(ctx)
	if err != nil || metaClean.Status != MetaStatusActiveClean {
		t.Fatalf("expected active_clean after startup recovery, got %+v (%v)", metaClean, err)
	}

	// Verify old generation 1 and generation 2 ciphertexts are 100% cryptographically undecryptable!
	for _, oldRec := range []StoredRecord{gen1Captured, gen2Captured} {
		oldAAD := ports.AEADRecordAAD{
			RequestID:     oldRec.RequestID,
			VirtualKeyID:  oldRec.VirtualKeyID,
			DEKGeneration: oldRec.DEKGeneration,
			ExpiresAtMs:   oldRec.ExpiresAtMs,
		}
		if _, err := aead.Open(oldRec.DEKGeneration, oldAAD, oldRec.Ciphertext); !errors.Is(err, ports.ErrAEADKeyShredded) {
			t.Fatalf("gen %d ciphertext MUST fail with ErrAEADKeyShredded, got %v", oldRec.DEKGeneration, err)
		}
	}

	// Write a post-recovery record on the new DEK generation and also re-insert old gen1 row to verify ReadRecords skips shredded frames.
	if err := sqlStore.AppendAndPrune(ctx, []StoredRecord{gen1Captured}, time.Now().UnixMilli(), DefaultMaxCiphertextBytes); err != nil {
		t.Fatal(err)
	}
	recRecovered.Enqueue(CaptureEvent{
		RequestID:    "req-post-shred-live",
		VirtualKeyID: "vk-local",
		Model:        "claude-opus-4-6",
		RequestBody:  []byte(`{"model":"claude-opus-4-6","clean":true}`),
	})
	if err := recRecovered.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	liveRecs, postStats, err := recRecovered.ReadRecords(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(liveRecs) != 1 || liveRecs[0].RequestID != "req-post-shred-live" || postStats.SkippedShredded != 1 {
		t.Fatalf("expected 1 live record and 1 SkippedShredded, got recs=%+v stats=%+v", liveRecs, postStats)
	}

	// Verify shared telemetry_ledger table & unique index are 100% intact and writable!
	var integrity string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("SQLite integrity_check failed: %q (%v)", integrity, err)
	}
	var actualLedgerRows int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM telemetry_ledger`).Scan(&actualLedgerRows); err != nil {
		t.Fatal(err)
	}
	if actualLedgerRows != ledgerInserted.Load() || actualLedgerRows < 55 {
		t.Fatalf("telemetry_ledger rows lost! db=%d expected=%d", actualLedgerRows, ledgerInserted.Load())
	}

	// Verify PRIMARY KEY / UNIQUE index on telemetry_ledger still rejects duplicate (request_id, attempt_no).
	if _, err := db.ExecContext(ctx,
		`INSERT INTO telemetry_ledger(request_id, attempt_no, virtual_key_id, billing_tier, cost_total_micros, created_at_ms)
		 VALUES ('ledger-b1-r0', 1, 'vk-metered', 'tier1_metered', 999, 1)`,
	); err == nil {
		t.Fatal("telemetry_ledger PRIMARY KEY unique index failed to reject duplicate entry")
	}

	// Verify new post-shred ledger writes continue succeeding.
	if err := insertLedgerBatch(9999, 3); err != nil {
		t.Fatalf("post-shred ledger write failed: %v", err)
	}
}

func TestT16a_40CanarySecretsZeroRawDiskLeakAndBusinessCodePreserved(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "telemetry.db")
	db := openSharedTelemetrySQLite(t, dbPath)
	defer db.Close()

	sqlStore, err := NewSQLPersistence(ctx, db)
	if err != nil {
		t.Fatal(err)
	}

	// 5 Managed Vault secrets (Canaries 01..05) dynamically registered in Scrubber dictionary.
	vaultSecrets := []string{
		"vlt-managed-alpha-CANARY01-9f8e7d6c5b4a",
		"vlt-managed-bravo+CANARY02/secret=key",
		`vlt-managed-"CANARY03"-echo-secret`,
		"vlt-managed-delta-CANARY04-upstream-cred",
		"vlt-managed-epsilon-CANARY05-subauth-9911",
	}

	scrubber := NewScrubber(vaultSecrets...)
	aead := newStdlibTestAEAD(true)
	rec, err := New(ctx, Config{
		Persistence: sqlStore,
		Cipher:      aead,
		Scrubber:    scrubber,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Define all 40 unique high-identifiability canary markers & full secret strings.
	type canarySpec struct {
		id     string
		marker string // Distinctive core substring that MUST NOT appear anywhere on disk or in decrypted output
		raw    string // Full injected secret form
	}

	canary02URLEncoded := url.QueryEscape(vaultSecrets[1])
	canary03JSONEscaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(vaultSecrets[2])
	canary05Base64 := base64.StdEncoding.EncodeToString([]byte(vaultSecrets[4]))

	canaries := []canarySpec{
		// 01..05: Managed Vault Secrets (raw, URL-encoded, JSON-escaped, in allowlisted header, Base64-encoded)
		{"01", "CANARY01", vaultSecrets[0]},
		{"02", "CANARY02", canary02URLEncoded},
		{"03", "CANARY03", canary03JSONEscaped},
		{"04", "CANARY04", vaultSecrets[3]},
		{"05", canary05Base64, canary05Base64},

		// 06..10: Sensitive HTTP Headers stripped by Pass 1A Allowlist
		{"06", "CANARY06", "CustomScheme hdr_secret_CANARY06_z9y8x7w6"},
		{"07", "CANARY07", "custom_xapikey_CANARY07_q1w2e3r4t5"},
		{"08", "CANARY08", "session_id=cookie_CANARY08_m9n8b7v6c5; HttpOnly"},
		{"09", "CANARY09", "__Host-auth=setcookie_CANARY09_p0o9i8u7y6; Secure"},
		{"10", "CANARY10", `Digest username="proxy_CANARY10_l5k4j3h2"`},

		// 11..15: OpenAI & Anthropic API/Session Keys
		{"11", "CANARY11", "sk-proj-CANARY11OpenAIProjKey9988776655443322"},
		{"12", "CANARY12", "sk-svcacct-CANARY12OpenAISvcAcct11223344556677"},
		{"13", "CANARY13", "sk-ant-api03-CANARY13AnthropicApi03KeyAbCdEfGhIjKlMn"},
		{"14", "CANARY14", "sk-ant-oat01-CANARY14AnthropicOAuthTokenXyZwVuTsRq"},
		{"15", "CANARY15", "sess-CANARY15OpenAISessionToken9876543210abcdef"},

		// 16..19: Google Gemini / Cloud / OAuth Secrets
		{"16", "CANARY16", "AIzaSyCANARY16GoogleGeminiApiKey1234567890"},
		{"17", "CANARY17", "ya29.a0CANARY17GoogleOAuthAccessToken987654321"},
		{"18", "CANARY18", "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y556677"},
		{"19", "CANARY19", "1//0gCANARY19GoogleRefreshTokenAbCdEfGhIjKlMnOp"},

		// 20..24: GitHub / GitLab / npm Tokens
		{"20", "CANARY20", "ghp_CANARY20GitHubPersonalToken1234567890"},
		{"21", "CANARY21", "gho_CANARY21GitHubOAuthAccessTok1234567890"},
		{"22", "CANARY22", "github_pat_11CANARY22GitHubFineGrainedPatToken123456"},
		{"23", "CANARY23", "glpat-CANARY23GitLabPersonalToken12345"},
		{"24", "CANARY24", "npm_CANARY24NpmRegistryPublishToken12345"},

		// 25..27: Slack Bot/User Tokens & Webhook
		{"25", "CANARY25", "xoxb-123456-789012-CANARY25SlackBotTokenAbCd"},
		{"26", "CANARY26", "xoxp-654321-210987-CANARY26SlackUserTokenXyZw"},
		{"27", "CANARY27", "hooks.slack.com/services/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9"},

		// 28..29: AWS Access Key ID & Secret Access Key
		{"28", "CANARY28", "AKIACANARY28AWSKEY99"},
		{"29", "CANARY29", `aws_secret_access_key = "CANARY29AwsSecretAccessKeyValue9988776655"`},

		// 30..32: PEM Private Keys (RSA, EC, OPENSSH)
		{"30", "CANARY30", "-----BEGIN RSA PRIVATE KEY-----\\nMIIECANARY30RsaPrivateKeyMaterialBase64Payload==\\n-----END RSA PRIVATE KEY-----"},
		{"31", "CANARY31", "-----BEGIN EC PRIVATE KEY-----\nMHcCCANARY31EcPrivateKeyMaterialBase64Payload==\n-----END EC PRIVATE KEY-----"},
		{"32", "CANARY32", "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlCANARY32OpenSshPrivateKeyMaterialPayload==\n-----END OPENSSH PRIVATE KEY-----"},

		// 33..35: JWT, Bearer, Basic Auth echoes
		{"33", "CANARY33", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJJRC0zMyJ9.CANARY33JwtSignaturePart998877"},
		{"34", "CANARY34", "Bearer CANARY34BearerEchoTokenInError99887766"},
		{"35", "CANARY35", "Basic CANARY35BasicAuthBase64Echo99887766=="},

		// 36..40: AI/Cloud Tokens, URL Userinfo, Query Key, Structured JSON Field
		{"36", "CANARY36", "hf_CANARY36HuggingFaceHubToken12345678"},
		{"37", "CANARY37", "gsk_CANARY37GroqCloudInferenceKey12345678"},
		{"38", "CANARY38", "https://admin:CANARY38UrlPasswordSecret99@db.internal.example:5432/prod"},
		{"39", "CANARY39", "https://generativelanguage.googleapis.com/v1beta/models?key=CANARY39UrlQueryApiKeySecret88"},
		{"40", "CANARY40", `"client_secret": "CANARY40StructuredJsonClientSecret77"`},
	}

	if len(canaries) != 40 {
		t.Fatalf("expected exactly 40 canaries, got %d", len(canaries))
	}

	// Preserve realistic business code & structured JSON alongside injected secrets.
	const businessCodeSnippet = `func computeFibonacci(n int) int { if n <= 1 { return n }; return computeFibonacci(n-1) + computeFibonacci(n-2) }`

	reqHeaders := http.Header{
		"Content-Type":        {"application/json"},
		"Anthropic-Version":   {"2023-06-01"},
		"User-Agent":          {"cpa-client/1.0 " + canaries[3].raw}, // Canary 04 inside allowlisted header!
		"Authorization":       {canaries[5].raw},                     // Canary 06
		"X-Api-Key":           {canaries[6].raw},                     // Canary 07
		"Cookie":              {canaries[7].raw},                     // Canary 08
		"Proxy-Authorization": {canaries[9].raw},                     // Canary 10
	}
	respHeaders := http.Header{
		"Content-Type": {"application/json"},
		"X-Request-Id": {"req-upstream-7788"},
		"Set-Cookie":   {canaries[8].raw}, // Canary 09
	}

	// Valid JSON request body containing business code + Canaries 01, 11..24, 30, 40.
	reqBodyJSON := fmt.Sprintf(`{
		"model": "claude-sonnet-4-5",
		"code": %q,
		"vault_raw": %q,
		"tokens": [%q, %q, %q, %q, %q, %q, %q, %q, %q, %q, %q, %q, %q, %q],
		"inline_pem": "%s",
		%s
	}`,
		businessCodeSnippet,
		canaries[0].raw,
		canaries[10].raw, canaries[11].raw, canaries[12].raw, canaries[13].raw, canaries[14].raw,
		canaries[15].raw, canaries[16].raw, canaries[17].raw, canaries[18].raw,
		canaries[19].raw, canaries[20].raw, canaries[21].raw, canaries[22].raw, canaries[23].raw,
		canaries[29].raw,
		canaries[39].raw,
	)

	// Verify reqBodyJSON starts as valid JSON before recording so we can verify JSON validity is preserved after scrubbing!
	var sanityJSON map[string]any
	if err := json.Unmarshal([]byte(reqBodyJSON), &sanityJSON); err != nil {
		t.Fatalf("reqBodyJSON template is not valid JSON: %v", err)
	}

	// Response body containing business summary + Canaries 05, 25..29, 36..39.
	respBodyJSON := fmt.Sprintf(`{
		"id": "msg_01Business",
		"answer": "Verified implementation of computeFibonacci(n int) int with O(2^n) complexity.",
		"vault_b64": %q,
		"slack_and_aws": [%q, %q, %q, %q],
		"aws_cfg": %q,
		"providers_and_urls": [%q, %q, %q, %q]
	}`,
		canaries[4].raw,
		canaries[24].raw, canaries[25].raw, canaries[26].raw, canaries[27].raw,
		canaries[28].raw,
		canaries[35].raw, canaries[36].raw, canaries[37].raw, canaries[38].raw,
	)
	if err := json.Unmarshal([]byte(respBodyJSON), &sanityJSON); err != nil {
		t.Fatalf("respBodyJSON template is not valid JSON: %v", err)
	}

	// Upstream echo & error message containing Canaries 02, 03, 31, 32, 33, 34, 35.
	upstreamEcho := []byte(fmt.Sprintf(
		"upstream debug echo: url_vault=%s json_vault=\"%s\" ec=%s ssh=%s",
		canaries[1].raw, canaries[2].raw, canaries[30].raw, canaries[31].raw,
	))
	errMsg := fmt.Sprintf(
		"upstream 401 rejected credentials: jwt=%s auth1=%s auth2=%s",
		canaries[32].raw, canaries[33].raw, canaries[34].raw,
	)

	enqRes := rec.Enqueue(CaptureEvent{
		RequestID:       "req-t16a-canaries",
		VirtualKeyID:    "vk-local-dev",
		Protocol:        ports.ProtocolAnthropic,
		Model:           "claude-sonnet-4-5",
		StatusCode:      401,
		RequestHeaders:  reqHeaders,
		ResponseHeaders: respHeaders,
		RequestBody:     []byte(reqBodyJSON),
		ResponseBody:    []byte(respBodyJSON),
		UpstreamEcho:    upstreamEcho,
		ErrorMessage:    errMsg,
	})
	if !enqRes.Accepted {
		t.Fatal("expected canary capture event to be accepted")
	}
	if err := rec.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	// 1) Raw disk byte scan across ALL SQLite files in tmpDir (telemetry.db, telemetry.db-wal, telemetry.db-shm)
	// BEFORE closing DB (while WAL frames are live on disk!).
	entries, err := os.ReadDir(tmpDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("failed reading temp dir: %v", err)
	}

	scannedFiles := 0
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		fpath := filepath.Join(tmpDir, ent.Name())
		rawDiskBytes, err := os.ReadFile(fpath)
		if err != nil {
			t.Fatalf("failed reading raw SQLite file %s: %v", fpath, err)
		}
		scannedFiles++
		for _, c := range canaries {
			if bytes.Contains(rawDiskBytes, []byte(c.raw)) {
				t.Fatalf("RAW DISK LEAK in %s: canary #%s raw secret found!", ent.Name(), c.id)
			}
			if bytes.Contains(rawDiskBytes, []byte(c.marker)) {
				t.Fatalf("RAW DISK LEAK in %s: canary #%s marker %q found!", ent.Name(), c.id, c.marker)
			}
		}
		// Also verify raw unencoded Vault secrets 01..05 never appear anywhere on disk.
		for idx, vs := range vaultSecrets {
			if bytes.Contains(rawDiskBytes, []byte(vs)) {
				t.Fatalf("RAW DISK LEAK in %s: vault secret #%d found!", ent.Name(), idx+1)
			}
		}
	}
	if scannedFiles == 0 {
		t.Fatal("expected at least 1 SQLite file on disk to be scanned")
	}

	// 2) Authorized decryption verification: 0 canaries survive in decrypted records,
	// while business code AND JSON structure remain 100% intact!
	decRecs, stats, err := rec.ReadRecords(ctx, 0)
	if err != nil || len(decRecs) != 1 || stats.Decrypted != 1 {
		t.Fatalf("expected 1 decrypted record, got len=%d stats=%+v err=%v", len(decRecs), stats, err)
	}
	got := decRecs[0]

	// Serialize the entire DecryptedRecord to inspect every header and body field at once.
	fullDecryptedJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range canaries {
		if bytes.Contains(fullDecryptedJSON, []byte(c.raw)) {
			t.Fatalf("DECRYPTED PAYLOAD LEAK: canary #%s raw secret survived scrubbing!", c.id)
		}
		if bytes.Contains(fullDecryptedJSON, []byte(c.marker)) {
			t.Fatalf("DECRYPTED PAYLOAD LEAK: canary #%s marker %q survived scrubbing!\ndecrypted=%s",
				c.id, c.marker, string(fullDecryptedJSON))
		}
	}
	for idx, vs := range vaultSecrets {
		if bytes.Contains(fullDecryptedJSON, []byte(vs)) {
			t.Fatalf("DECRYPTED PAYLOAD LEAK: vault secret #%d survived scrubbing!", idx+1)
		}
	}

	// Non-allowlisted headers MUST be stripped completely; allowlisted headers MUST remain (with Canary 04 scrubbed).
	for _, forbiddenHdr := range []string{"Authorization", "X-Api-Key", "Cookie", "Proxy-Authorization"} {
		if _, exists := got.RequestHeaders[forbiddenHdr]; exists {
			t.Fatalf("forbidden request header %s was not stripped", forbiddenHdr)
		}
	}
	if _, exists := got.ResponseHeaders["Set-Cookie"]; exists {
		t.Fatal("forbidden Set-Cookie response header was not stripped")
	}
	if ua := got.RequestHeaders["User-Agent"]; len(ua) != 1 || !strings.Contains(ua[0], VaultSecretMask) {
		t.Fatalf("expected User-Agent to retain client prefix with Vault mask, got %v", ua)
	}

	// Verify scrubbed RequestBody and ResponseBody remain 100% valid JSON AND retain business code!
	var parsedReq map[string]any
	if err := json.Unmarshal([]byte(got.RequestBody), &parsedReq); err != nil {
		t.Fatalf("scrubbed RequestBody broke JSON structure: %v\nbody=%s", err, got.RequestBody)
	}
	if parsedReq["code"] != businessCodeSnippet {
		t.Fatalf("business code corrupted by scrubber:\ngot:  %v\nwant: %s", parsedReq["code"], businessCodeSnippet)
	}
	if parsedReq["model"] != "claude-sonnet-4-5" {
		t.Fatalf("model field corrupted: %v", parsedReq["model"])
	}

	var parsedResp map[string]any
	if err := json.Unmarshal([]byte(got.ResponseBody), &parsedResp); err != nil {
		t.Fatalf("scrubbed ResponseBody broke JSON structure: %v\nbody=%s", err, got.ResponseBody)
	}
	if !strings.Contains(got.ResponseBody, "computeFibonacci(n int) int") {
		t.Fatalf("business response summary missing: %s", got.ResponseBody)
	}

	_ = rec.Close()
}

func TestFlightRecorder2MiBTruncationRingEvictionAndFailClosedNoVault(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "limits.db")
	db := openSharedTelemetrySQLite(t, dbPath)
	defer db.Close()

	sqlStore, err := NewSQLPersistence(ctx, db)
	if err != nil {
		t.Fatal(err)
	}

	// 1) Fail-closed when Vault / AEADCipher is unavailable: 0 records persisted, no plaintext fallback.
	disabledRec, err := New(ctx, Config{
		Persistence: sqlStore,
		Cipher:      newStdlibTestAEAD(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if st := disabledRec.Status(); st.Enabled || st.DisabledReason != "vault_unavailable" {
		t.Fatalf("expected disabled with vault_unavailable, got %+v", st)
	}
	if res := disabledRec.Enqueue(CaptureEvent{RequestID: "r-blocked", RequestBody: []byte("secret")}); res.Accepted {
		t.Fatal("disabled recorder must not accept events")
	}
	_ = disabledRec.Close()

	// 2) > 2 MiB payload truncation + ring ciphertext cap pruning.
	const testRingCap = 16 * 1024
	aead := newStdlibTestAEAD(true)
	rec, err := New(ctx, Config{
		Persistence:        sqlStore,
		Cipher:             aead,
		MaxPlaintextBytes:  MaxRecordPlaintextBytes, // 2 MiB
		MaxCiphertextBytes: testRingCap,             // 16 KiB ring cap to verify oldest eviction
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()

	// Enqueue a 2.5 MiB payload -> must be accepted, truncated to 2 MiB, and flagged PayloadTruncated=true.
	oversizeBody := bytes.Repeat([]byte("A"), 2*1024*1024+512*1024)
	enq := rec.Enqueue(CaptureEvent{
		RequestID:    "req-oversize-2m",
		VirtualKeyID: "vk-local",
		RequestBody:  oversizeBody,
	})
	if !enq.Accepted || !enq.PayloadTruncated {
		t.Fatalf("expected Accepted=true and PayloadTruncated=true, got %+v", enq)
	}
	if err := rec.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	recs, _, err := rec.ReadRecords(ctx, 0)
	if err != nil || len(recs) != 1 || !recs[0].PayloadTruncated || len(recs[0].RequestBody) != MaxRecordPlaintextBytes {
		t.Fatalf("unexpected truncated record: len=%d err=%v", len(recs), err)
	}

	// Push high-entropy incompressible payloads so total ciphertext exceeds testRingCap and triggers FIFO ring eviction.
	for i := range 12 {
		rnd := make([]byte, 2400)
		_, _ = rand.Read(rnd)
		rec.Enqueue(CaptureEvent{
			RequestID:    fmt.Sprintf("req-ring-%d", i),
			VirtualKeyID: "vk-local",
			RequestBody:  []byte(base64.StdEncoding.EncodeToString(rnd)),
		})
	}
	if err := rec.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	stored, err := sqlStore.ListRecords(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var sumBytes int64
	for _, sr := range stored {
		sumBytes += sr.CiphertextBytes
		if sr.RequestID == "req-oversize-2m" || sr.RequestID == "req-ring-0" {
			t.Fatalf("expected oldest record %s to be evicted by ciphertext ring cap", sr.RequestID)
		}
	}
	if sumBytes > testRingCap || len(stored) == 0 {
		t.Fatalf("ciphertext ring cap violated: sumBytes=%d count=%d", sumBytes, len(stored))
	}
}
