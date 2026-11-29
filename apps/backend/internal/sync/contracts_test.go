package sync_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	mibusync "github.com/choiruladamm/mibu/apps/backend/internal/sync"
)

const (
	testFieldID         = "id"
	testFieldCreatedAt  = "created_at"
	testFieldUpdatedAt  = "updated_at"
	testFieldDeletedAt  = "deleted_at"
	testFieldAmount     = "amount"
	testFieldCategoryID = "category_id"
	testFieldPlace      = "place"
	testFieldNote       = "note"
	testKeyMutations    = "mutations"
	testTxUUID          = "550e8400-e29b-41d4-a716-446655440010"
)

type fieldSpec struct {
	Type       string   `json:"type"`
	Nullable   bool     `json:"nullable"`
	References string   `json:"references,omitempty"`
	Default    any      `json:"default,omitempty"`
	Values     []string `json:"values,omitempty"`
}

type entityFixture struct {
	Entity  string               `json:"entity"`
	Fields  map[string]fieldSpec `json:"fields"`
	Example mibusync.Patch       `json:"example"`
}

type pushFixture struct {
	Request struct {
		Mutations []mibusync.Mutation `json:"mutations"`
	} `json:"request"`
	Response mibusync.PushResponse `json:"response"`
}

type pullFixture struct {
	Request struct {
		After int64 `json:"after"`
		Limit int   `json:"limit"`
	} `json:"request"`
	Response mibusync.PullResponse `json:"response"`
}

func contractsDirFS() fs.FS {
	return os.DirFS(filepath.Join("..", "..", "..", "..", "contracts", "sync"))
}

func TestSyncContractFixtures(t *testing.T) {
	t.Parallel()

	contractsFS := contractsDirFS()

	entries, err := fs.ReadDir(contractsFS, ".")
	if err != nil {
		t.Fatalf("read contracts directory: %v", err)
	}

	serverSpecs := mibusync.AllEntities()
	seenEntities := make(map[string]bool, len(serverSpecs))

	for name := range serverSpecs {
		seenEntities[name] = false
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

			validatePushFixture(t, raw, seenEntities)
		case "pull.example.json":
			sawPull = true

			validatePullFixture(t, raw, seenEntities)
		default:
			validateNamedEntityFixture(t, name, raw, serverSpecs, seenEntities)
		}
	}

	assertAllFixturesSeen(t, seenEntities, sawPush, sawPull)
}

func validateNamedEntityFixture(
	t *testing.T,
	fileName string,
	raw []byte,
	serverSpecs map[string]mibusync.EntitySpec,
	seenEntities map[string]bool,
) {
	t.Helper()

	entityName := strings.TrimSuffix(fileName, ".json")

	spec, ok := serverSpecs[entityName]
	if !ok {
		t.Fatalf("fixture %s has no matching server entity spec", fileName)
	}

	seenEntities[entityName] = true

	validateEntityFixture(t, entityName, raw, spec)
}

func assertAllFixturesSeen(t *testing.T, seenEntities map[string]bool, sawPush, sawPull bool) {
	t.Helper()

	for entity, seen := range seenEntities {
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
	serverSpec mibusync.EntitySpec,
) {
	t.Helper()

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var fixture entityFixture
	if err := dec.Decode(&fixture); err != nil {
		t.Fatalf("parse %s.json: %v", expectedName, err)
	}

	if fixture.Entity != expectedName {
		t.Errorf("%s.json: got entity %q, want %q", expectedName, fixture.Entity, expectedName)
	}

	assertSyncColumnsAndProfileScope(t, expectedName, fixture.Fields)
	assertFixtureFieldsMatchServer(t, expectedName, fixture, serverSpec)
	assertExamplePassesServerValidation(t, expectedName, fixture.Example, serverSpec)
}

func assertSyncColumnsAndProfileScope(t *testing.T, entity string, fields map[string]fieldSpec) {
	t.Helper()

	for _, required := range []string{testFieldID, testFieldCreatedAt, testFieldUpdatedAt, testFieldDeletedAt} {
		if _, ok := fields[required]; !ok {
			t.Errorf("%s.json: missing sync column %q", entity, required)
		}
	}

	if entity != mibusync.EntityProfiles {
		return
	}

	for _, localOnly := range []string{"hide_amounts", "recent_searches"} {
		if _, ok := fields[localOnly]; ok {
			t.Errorf("profiles.json must not include device-local field %q", localOnly)
		}
	}
}

func assertFixtureFieldsMatchServer(
	t *testing.T,
	entity string,
	fixture entityFixture,
	serverSpec mibusync.EntitySpec,
) {
	t.Helper()

	if len(fixture.Fields) != len(serverSpec.Fields) {
		t.Errorf(
			"%s.json: field count = %d, server spec has %d",
			entity,
			len(fixture.Fields),
			len(serverSpec.Fields),
		)
	}

	for field, fspec := range fixture.Fields {
		srvField, ok := serverSpec.Fields[field]
		if !ok {
			t.Errorf("%s.json: field %q missing in server spec", entity, field)

			continue
		}

		assertFieldSpecMatches(t, entity, field, fspec, srvField)

		if _, ok := fixture.Example[field]; !ok {
			t.Errorf("%s.json: example missing field %q", entity, field)
		}
	}

	for field := range fixture.Example {
		if _, ok := fixture.Fields[field]; !ok {
			t.Errorf("%s.json: example has undeclared field %q", entity, field)
		}
	}
}

func assertExamplePassesServerValidation(
	t *testing.T,
	entity string,
	example mibusync.Patch,
	serverSpec mibusync.EntitySpec,
) {
	t.Helper()

	exampleID, ok := example[testFieldID].(string)
	if !ok {
		t.Fatalf("%s.json: example id is not a string", entity)
	}

	userID := uuid.MustParse(exampleID)
	if _, err := mibusync.ValidatePatch(serverSpec, exampleID, userID, example, true); err != nil {
		t.Errorf("%s.json: example failed server ValidatePatch: %v", entity, err)
	}
}

func assertFieldSpecMatches(
	t *testing.T,
	entity string,
	field string,
	fixture fieldSpec,
	server mibusync.FieldSpec,
) {
	t.Helper()

	if fixture.Type != server.Type.String() {
		t.Errorf("%s.%s: fixture type %q != server type %q", entity, field, fixture.Type, server.Type)
	}

	if fixture.Nullable != server.IsNullable {
		t.Errorf("%s.%s: fixture nullable=%v != server nullable=%v", entity, field, fixture.Nullable, server.IsNullable)
	}

	if !slices.Equal(fixture.Values, server.Values) {
		t.Errorf("%s.%s: fixture values %v != server values %v", entity, field, fixture.Values, server.Values)
	}

	wantRef := ""
	if server.RefEntity != "" {
		wantRef = server.RefEntity + ".id"
	}

	if fixture.References != wantRef {
		t.Errorf("%s.%s: fixture references %q != server references %q", entity, field, fixture.References, wantRef)
	}

	fixtureHasDefault := fixture.Default != nil
	if fixtureHasDefault != server.HasDefault {
		t.Errorf("%s.%s: fixture hasDefault=%v != server hasDefault=%v", entity, field, fixtureHasDefault, server.HasDefault)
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

	if fixture.Response.SyncID <= 0 {
		t.Errorf("push.example.json: expected positive response sync_id, got %d", fixture.Response.SyncID)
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
