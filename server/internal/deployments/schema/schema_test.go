// Package schema conformance-tests the deploy.jobs message contract against its
// canonical JSON Schema at the repo root (schemas/deploy-jobs-v1.schema.json).
// This package intentionally does not import the missing-contract-style
// internals; it validates the shared schema and shared fixtures so both
// services are proven to accept the same version.
package schema

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"Zero_Devops/server/internal/deployments/contract"

	"github.com/santhosh-tekuri/jsonschema/v5"
)

const (
	schemaRel   = "../../../../schemas/deploy-jobs-v1.schema.json"
	fixturesRel = "../../../../schemas/fixtures"
)

func compileSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	// Compiling also validates the schema file against its declared
	// draft 2020-12 meta-schema: a broken schema fails here.
	schema, err := jsonschema.Compile(schemaRel)
	if err != nil {
		t.Fatalf("compile shared deploy-jobs schema: %v", err)
	}
	return schema
}

func TestSchemaCompiles(t *testing.T) {
	compileSchema(t)
}

func TestProjectBuildOutboxPayloadConformsToV3(t *testing.T) {
	v3, err := jsonschema.Compile("../../../../schemas/deploy-jobs-v3.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(fixturesRel, "valid-manual.json"))
	if err != nil {
		t.Fatal(err)
	}
	req, err := contract.DecodeV1(raw)
	if err != nil {
		t.Fatal(err)
	}
	version, body, err := contract.EncodeOutboxV3(req, true, 8)
	if err != nil || version != contract.VersionV3 {
		t.Fatalf("outbox version %d: %v", version, err)
	}
	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if err := v3.Validate(doc); err != nil {
		t.Fatalf("V3 payload rejected by shared schema: %v", err)
	}
	fields := doc.(map[string]any)
	fields["generation"] = float64(0)
	if err := v3.Validate(fields); err == nil {
		t.Fatal("V3 schema accepted generation zero")
	}
}

func TestOptedInOutboxPayloadConformsToV2(t *testing.T) {
	v2, err := jsonschema.Compile("../../../../schemas/deploy-jobs-v2.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []string{"valid-manual.json", "valid-webhook-push.json"} {
		t.Run(fixture, func(t *testing.T) {
			//nolint:gosec // Fixture names are constants, not request data.
			raw, err := os.ReadFile(filepath.Join(fixturesRel, fixture))
			if err != nil {
				t.Fatal(err)
			}
			req, err := contract.DecodeV1(raw)
			if err != nil {
				t.Fatal(err)
			}
			version, body, err := contract.EncodeOutbox(req, true)
			if err != nil || version != contract.VersionV2 {
				t.Fatalf("outbox version %d: %v", version, err)
			}
			var doc any
			if err := json.Unmarshal(body, &doc); err != nil {
				t.Fatal(err)
			}
			if err := v2.Validate(doc); err != nil {
				t.Fatalf("V2 payload rejected by shared schema: %v", err)
			}
		})
	}
}

func TestFixturesConformToSharedSchema(t *testing.T) {
	schema := compileSchema(t)

	entries, err := os.ReadDir(fixturesRel)
	if err != nil {
		t.Fatalf("read fixtures dir %s: %v", fixturesRel, err)
	}
	if len(entries) == 0 {
		t.Fatalf("no fixtures found in %s", fixturesRel)
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		t.Run(entry.Name(), func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(fixturesRel, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}

			var doc any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("fixture is not valid JSON: %v", err)
			}

			verr := schema.Validate(doc)
			switch {
			case strings.HasPrefix(entry.Name(), "valid-"):
				if verr != nil {
					t.Fatalf("valid fixture rejected by shared schema: %v", verr)
				}
			case strings.HasPrefix(entry.Name(), "invalid-"):
				if verr == nil {
					t.Fatalf("invalid fixture accepted by shared schema: %s", entry.Name())
				}
			default:
				t.Fatalf("fixture %s must be named valid-* or invalid-*", entry.Name())
			}
		})
	}
}

// TestValidFixturesDecodeAsContract ties the schema back to this module's Go
// implementation: every valid fixture must also survive contract.DecodeV1.
// (The inverse does not hold — Go unmarshal is lenient about unknown fields,
// so invalid-unknown-field.json is rejected by the schema but not by Go.)
func TestValidFixturesDecodeAsContract(t *testing.T) {
	entries, err := os.ReadDir(fixturesRel)
	if err != nil {
		t.Fatalf("read fixtures dir %s: %v", fixturesRel, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "valid-") {
			continue
		}
		t.Run(entry.Name(), func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(fixturesRel, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := contract.DecodeV1(raw); err != nil {
				t.Fatalf("valid fixture rejected by contract.DecodeV1: %v", err)
			}
		})
	}
}
