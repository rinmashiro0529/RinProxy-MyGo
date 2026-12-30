package domain_test

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"cpa-quota-mygo/internal/core/domain"
)

type serverURLsFixture struct {
	SchemaVersion int                    `json:"schemaVersion"`
	Fixture       string                 `json:"fixture"`
	Cases         []serverURLFixtureCase `json:"cases"`
}

type serverURLFixtureCase struct {
	ID     string `json:"id"`
	Input  string `json:"input"`
	Expect struct {
		Outcome          string `json:"outcome"`
		Canonical        string `json:"canonical"`
		ServerIdentifier string `json:"serverIdentifier"`
		Error            string `json:"error"`
		Reason           string `json:"reason"`
	} `json:"expect"`
}

func requireFixtureErrorKind(t *testing.T, err error, kind domain.ErrorKind) {
	t.Helper()
	var cpaErr *domain.CPAError
	if !errors.As(err, &cpaErr) || cpaErr.Kind != kind {
		t.Fatalf("expected error kind %q, got %v", kind, err)
	}
}

func TestFixtureServerURLs(t *testing.T) {
	data, err := os.ReadFile("../../../testdata/connection/server-urls-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture serverURLsFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.SchemaVersion != 1 || fixture.Fixture != "connection.server-urls.v1" {
		t.Fatalf("unexpected fixture header: version=%d name=%q", fixture.SchemaVersion, fixture.Fixture)
	}
	if len(fixture.Cases) != 26 {
		t.Fatalf("expected 26 server URL cases, got %d", len(fixture.Cases))
	}

	for _, tc := range fixture.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			if tc.ID == "" {
				t.Fatal("fixture case has empty id")
			}
			got, err := domain.NewCPAServer(tc.Input)
			switch tc.Expect.Outcome {
			case "accept":
				if err != nil {
					t.Fatalf("NewCPAServer rejected input: %v", err)
				}
				if got.Identifier() != tc.Expect.Canonical {
					t.Fatalf("canonical mismatch: got %q, want %q", got.Identifier(), tc.Expect.Canonical)
				}
				if got.Identifier() != tc.Expect.ServerIdentifier {
					t.Fatalf("server identifier mismatch: got %q, want %q", got.Identifier(), tc.Expect.ServerIdentifier)
				}

				encoded, err := json.Marshal(got)
				if err != nil {
					t.Fatalf("marshal canonical server: %v", err)
				}
				var restored domain.CPAServer
				if err := json.Unmarshal(encoded, &restored); err != nil {
					t.Fatalf("unmarshal canonical server revalidation failed: %v", err)
				}
				if restored != got || restored.Identifier() != tc.Expect.Canonical {
					t.Fatalf("round-trip mismatch: got %q, want %q", restored.Identifier(), tc.Expect.Canonical)
				}

				inputJSON, err := json.Marshal(tc.Input)
				if err != nil {
					t.Fatalf("marshal fixture input: %v", err)
				}
				var direct domain.CPAServer
				if err := json.Unmarshal(inputJSON, &direct); err != nil {
					t.Fatalf("unmarshal original input revalidation failed: %v", err)
				}
				if direct != got {
					t.Fatalf("direct unmarshal mismatch: got %q, want %q", direct.Identifier(), got.Identifier())
				}
			case "reject":
				if tc.Expect.Error != string(domain.InvalidServer) || tc.Expect.Reason == "" {
					t.Fatalf("malformed reject expectation: error=%q reason=%q", tc.Expect.Error, tc.Expect.Reason)
				}
				if err == nil {
					t.Fatalf("NewCPAServer accepted input as %q", got.Identifier())
				}
				requireFixtureErrorKind(t, err, domain.InvalidServer)

				inputJSON, marshalErr := json.Marshal(tc.Input)
				if marshalErr != nil {
					t.Fatalf("marshal fixture input: %v", marshalErr)
				}
				var restored domain.CPAServer
				unmarshalErr := json.Unmarshal(inputJSON, &restored)
				if unmarshalErr == nil {
					t.Fatalf("JSON unmarshal accepted input as %q", restored.Identifier())
				}
				requireFixtureErrorKind(t, unmarshalErr, domain.InvalidServer)
				if restored.Identifier() != "" {
					t.Fatalf("failed unmarshal mutated server to %q", restored.Identifier())
				}
			default:
				t.Fatalf("unknown fixture outcome %q", tc.Expect.Outcome)
			}
		})
	}
}
