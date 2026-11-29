package sync_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fieldSpec struct {
	Type       string `json:"type"`
	Nullable   bool   `json:"nullable"`
	References string `json:"references,omitempty"`
	Default    any    `json:"default,omitempty"`
	Values     []any  `json:"values,omitempty"`
}

type entityFixture struct {
	Entity  string               `json:"entity"`
	Fields  map[string]fieldSpec `json:"fields"`
	Example map[string]any       `json:"example"`
}

type pushMutation struct {
	MutationID string         `json:"mutation_id"`
	GroupID    string         `json:"group_id"`
	Entity     string         `json:"entity"`
	ID         string         `json:"id"`
	Patch      map[string]any `json:"patch"`
}

type pushResult struct {
	MutationID string `json:"mutation_id"`
	Status     string `json:"status"`
	SyncID     int64  `json:"sync_id,omitempty"`
	Error      string `json:"error,omitempty"`
}

type pushFixture struct {
	Request struct {
		Mutations []pushMutation `json:"mutations"`
	} `json:"request"`
	Response struct {
		Results []pushResult `json:"results"`
	} `json:"response"`
}

type pullRecord struct {
	Entity string         `json:"entity"`
	ID     string         `json:"id"`
	SyncID int64          `json:"sync_id"`
	Data   map[string]any `json:"data"`
}

type pullFixture struct {
	Request struct {
		After int64 `json:"after"`
		Limit int   `json:"limit"`
	} `json:"request"`
	Response struct {
		Records []pullRecord `json:"records"`
		SyncID  int64        `json:"sync_id"`
		HasMore bool         `json:"has_more"`
	} `json:"response"`
}

func TestSyncContractFixtures(t *testing.T) {
	t.Parallel()

	contractsDir := filepath.Join("..", "..", "..", "..", "contracts", "sync")
	contractsFS := os.DirFS(contractsDir)

	entries, err := fs.ReadDir(contractsFS, ".")
	if err != nil {
		t.Fatalf("read contracts directory: %v", err)
	}

	expectedEntities := map[string]bool{
		"profiles":     false,
		"categories":   false,
		"transactions": false,
		"budgets":      false,
		"limits":       false,
		"period_rules": false,
	}

	allowedTypes := map[string]bool{
		"uuid":      true,
		"timestamp": true,
		"integer":   true,
		"string":    true,
		"boolean":   true,
		"enum":      true,
	}

	var sawPush, sawPull bool

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		name := entry.Name()

		raw, err := fs.ReadFile(contractsFS, name)
		if err != nil {
			t.Fatalf("read fixture %s: %v", name, err)
		}

		switch name {
		case "push.example.json":
			sawPush = true

			validatePushFixture(t, raw, expectedEntities)
		case "pull.example.json":
			sawPull = true

			validatePullFixture(t, raw, expectedEntities)
		default:
			entityName := strings.TrimSuffix(name, ".json")
			if _, ok := expectedEntities[entityName]; ok {
				expectedEntities[entityName] = true
			}

			validateEntityFixture(t, entityName, raw, allowedTypes)
		}
	}

	for entity, seen := range expectedEntities {
		if !seen {
			t.Errorf("missing entity fixture %s.json", entity)
		}
	}

	if !sawPush {
		t.Error("missing push.example.json")
	}

	if !sawPull {
		t.Error("missing pull.example.json")
	}
}

func validateEntityFixture(
	t *testing.T,
	expectedName string,
	raw []byte,
	allowedTypes map[string]bool,
) {
	t.Helper()

	var fixture entityFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse %s.json: %v", expectedName, err)
	}

	if fixture.Entity != expectedName {
		t.Errorf("%s.json: got entity %q, want %q", expectedName, fixture.Entity, expectedName)
	}

	for _, required := range []string{"id", "created_at", "updated_at", "deleted_at"} {
		if _, ok := fixture.Fields[required]; !ok {
			t.Errorf("%s.json: missing sync column %q", expectedName, required)
		}
	}

	for field, spec := range fixture.Fields {
		if !allowedTypes[spec.Type] {
			t.Errorf("%s.json: field %q has unknown type %q", expectedName, field, spec.Type)
		}

		if _, ok := fixture.Example[field]; !ok {
			t.Errorf("%s.json: example missing field %q", expectedName, field)
		}
	}

	for field := range fixture.Example {
		if _, ok := fixture.Fields[field]; !ok {
			t.Errorf("%s.json: example has undeclared field %q", expectedName, field)
		}
	}
}

func validatePushFixture(t *testing.T, raw []byte, knownEntities map[string]bool) {
	t.Helper()

	var fixture pushFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse push.example.json: %v", err)
	}

	if len(fixture.Request.Mutations) == 0 {
		t.Fatal("push.example.json: expected at least one mutation")
	}

	if len(fixture.Response.Results) != len(fixture.Request.Mutations) {
		t.Fatalf(
			"push.example.json: got %d results for %d mutations",
			len(fixture.Response.Results),
			len(fixture.Request.Mutations),
		)
	}

	for i, m := range fixture.Request.Mutations {
		if m.MutationID == "" || m.GroupID == "" || m.ID == "" {
			t.Errorf("push.example.json: mutation %d missing required id fields", i)
		}

		if _, ok := knownEntities[m.Entity]; !ok {
			t.Errorf("push.example.json: mutation %d has unknown entity %q", i, m.Entity)
		}

		if len(m.Patch) == 0 {
			t.Errorf("push.example.json: mutation %d has empty patch", i)
		}
	}
}

func validatePullFixture(t *testing.T, raw []byte, knownEntities map[string]bool) {
	t.Helper()

	var fixture pullFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse pull.example.json: %v", err)
	}

	if len(fixture.Response.Records) == 0 {
		t.Fatal("pull.example.json: expected at least one record")
	}

	if fixture.Response.SyncID <= 0 {
		t.Errorf("pull.example.json: expected positive sync_id, got %d", fixture.Response.SyncID)
	}

	for i, rec := range fixture.Response.Records {
		if _, ok := knownEntities[rec.Entity]; !ok {
			t.Errorf("pull.example.json: record %d has unknown entity %q", i, rec.Entity)
		}

		if rec.ID == "" || rec.SyncID <= 0 || len(rec.Data) == 0 {
			t.Errorf("pull.example.json: record %d missing required fields", i)
		}
	}
}
