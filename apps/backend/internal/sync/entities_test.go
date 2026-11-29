package sync_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	mibusync "github.com/choiruladamm/mibu/apps/backend/internal/sync"
)

type validatePatchCase struct {
	name     string
	entity   string
	recordID string
	isNew    bool
	rawJSON  string
	wantErr  string
}

func runValidatePatchCases(t *testing.T, userID uuid.UUID, cases []validatePatchCase) {
	t.Helper()

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			spec, ok := mibusync.LookupEntity(tt.entity)
			if !ok {
				t.Fatalf("unknown test entity %q", tt.entity)
			}

			var patch mibusync.Patch
			if err := json.Unmarshal([]byte(tt.rawJSON), &patch); err != nil {
				t.Fatalf("unmarshal test patch: %v", err)
			}

			got, err := mibusync.ValidatePatch(spec, tt.recordID, userID, patch, tt.isNew)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErr)
				}

				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got error %q, want substring %q", err.Error(), tt.wantErr)
				}

				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tt.isNew && got.Fields[testFieldID] != tt.recordID {
				t.Errorf("new record id = %v, want %q", got.Fields[testFieldID], tt.recordID)
			}
		})
	}
}

func TestPatchUnmarshalJSONPreservesNumbers(t *testing.T) {
	t.Parallel()

	var patch mibusync.Patch
	if err := json.Unmarshal([]byte(`{"amount": -45000, "float": 1.5, "whole_float": 1.0}`), &patch); err != nil {
		t.Fatalf("unmarshal patch: %v", err)
	}

	for key, want := range map[string]string{
		testFieldAmount: "-45000",
		"float":         "1.5",
		"whole_float":   "1.0",
	} {
		num, ok := patch[key].(json.Number)
		if !ok {
			t.Fatalf("patch[%q] has type %T, want json.Number", key, patch[key])
		}

		if num.String() != want {
			t.Errorf("patch[%q] = %q, want %q", key, num.String(), want)
		}
	}
}

func TestValidatePatchTypesAndEnums(t *testing.T) {
	t.Parallel()

	userID := uuid.MustParse("550e8400-e29b-41d4-a716-446655440000")
	otherID := "550e8400-e29b-41d4-a716-446655440099"
	catID := "550e8400-e29b-41d4-a716-446655440001"
	txID := testTxUUID
	ts := testTimestamp1

	runValidatePatchCases(t, userID, []validatePatchCase{
		{
			name:     "valid new transaction populates defaults",
			entity:   mibusync.EntityTransactions,
			recordID: txID,
			isNew:    true,
			rawJSON:  `{"amount": -45000, "at": "` + ts + `", "created_at": "` + ts + `", "updated_at": "` + ts + `"}`,
		},
		{
			name:     "valid partial update on existing transaction",
			entity:   mibusync.EntityTransactions,
			recordID: txID,
			isNew:    false,
			rawJSON:  `{"note": "edited", "updated_at": "` + ts + `"}`,
		},
		{
			name:     "rejects float amount 1.5",
			entity:   mibusync.EntityTransactions,
			recordID: txID,
			rawJSON:  `{"amount": 1.5}`,
			wantErr:  "must be an integer",
		},
		{
			name:     "rejects float literal 1.0",
			entity:   mibusync.EntityTransactions,
			recordID: txID,
			rawJSON:  `{"amount": 1.0}`,
			wantErr:  "must be an integer",
		},
		{
			name:     "rejects scientific notation integer",
			entity:   mibusync.EntityTransactions,
			recordID: txID,
			rawJSON:  `{"amount": 1e5}`,
			wantErr:  "must be an integer",
		},
		{
			name:     "rejects invalid enum on category kind",
			entity:   mibusync.EntityCategories,
			recordID: catID,
			rawJSON:  `{"kind": "transfer"}`,
			wantErr:  "invalid value",
		},
		{
			name:     "rejects invalid enum on period_rules shift",
			entity:   mibusync.EntityPeriodRules,
			recordID: otherID,
			rawJSON:  `{"shift": "nextWorkday"}`,
			wantErr:  "invalid value",
		},
		{
			name:     "rejects invalid timestamp format",
			entity:   mibusync.EntityTransactions,
			recordID: txID,
			rawJSON:  `{"at": "2026-10-15"}`,
			wantErr:  "rfc3339",
		},
		{
			name:     "rejects wrong type for boolean",
			entity:   mibusync.EntityCategories,
			recordID: catID,
			rawJSON:  `{"is_payday": "true"}`,
			wantErr:  "must be a boolean",
		},
	})
}

func TestValidatePatchConstraints(t *testing.T) {
	t.Parallel()

	userID := uuid.MustParse("550e8400-e29b-41d4-a716-446655440000")
	otherID := "550e8400-e29b-41d4-a716-446655440099"
	catID := "550e8400-e29b-41d4-a716-446655440001"
	txID := testTxUUID
	ts := testTimestamp1

	runValidatePatchCases(t, userID, []validatePatchCase{
		{
			name:     "rejects unknown field",
			entity:   mibusync.EntityTransactions,
			recordID: txID,
			rawJSON:  `{"unexpected": "value"}`,
			wantErr:  "unknown field",
		},
		{
			name:     "rejects device-local hide_amounts on profiles",
			entity:   mibusync.EntityProfiles,
			recordID: userID.String(),
			rawJSON:  `{"hide_amounts": 1}`,
			wantErr:  "unknown field",
		},
		{
			name:     "rejects device-local recent_searches on profiles",
			entity:   mibusync.EntityProfiles,
			recordID: userID.String(),
			rawJSON:  `{"recent_searches": "kopi"}`,
			wantErr:  "unknown field",
		},
		{
			name:     "rejects profile id not matching user id",
			entity:   mibusync.EntityProfiles,
			recordID: otherID,
			rawJSON:  `{"payday": 25}`,
			wantErr:  "profile id must match user id",
		},
		{
			name:     "accepts valid profile matching user id",
			entity:   mibusync.EntityProfiles,
			recordID: userID.String(),
			isNew:    true,
			rawJSON:  `{"payday": 25, "created_at": "` + ts + `", "updated_at": "` + ts + `"}`,
		},
		{
			name:     "rejects null on non-nullable limit category_id",
			entity:   mibusync.EntityLimits,
			recordID: otherID,
			rawJSON:  `{"category_id": null}`,
			wantErr:  "cannot be null",
		},
		{
			name:     "accepts null on nullable transaction category_id",
			entity:   mibusync.EntityTransactions,
			recordID: txID,
			rawJSON:  `{"category_id": null}`,
		},
		{
			name:     "rejects missing required field on new record",
			entity:   mibusync.EntityCategories,
			recordID: catID,
			isNew:    true,
			rawJSON:  `{"name": "makan", "created_at": "` + ts + `", "updated_at": "` + ts + `"}`,
			wantErr:  "missing required field",
		},
		{
			name:     "rejects mismatched id inside patch",
			entity:   mibusync.EntityTransactions,
			recordID: txID,
			rawJSON:  `{"id": "` + otherID + `"}`,
			wantErr:  "patch id must match mutation id",
		},
		{
			name:     "rejects invalid uuid record id",
			entity:   mibusync.EntityTransactions,
			recordID: "not-a-uuid",
			rawJSON:  `{"note": "test"}`,
			wantErr:  "invalid record id",
		},
		{
			name:     "rejects empty patch",
			entity:   mibusync.EntityTransactions,
			recordID: txID,
			rawJSON:  `{}`,
			wantErr:  "must not be empty",
		},
	})
}

func TestValidatePatchDefaultsPopulatedOnCreate(t *testing.T) {
	t.Parallel()

	spec, ok := mibusync.LookupEntity(mibusync.EntityTransactions)
	if !ok {
		t.Fatal("transactions spec missing")
	}

	userID := uuid.New()
	txID := uuid.NewString()

	validated, err := mibusync.ValidatePatch(spec, txID, userID, map[string]any{
		testFieldAmount:    int64(-15000),
		"at":               testTimestamp1,
		testFieldCreatedAt: testTimestamp1,
		testFieldUpdatedAt: testTimestamp1,
	}, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for field, want := range map[string]any{
		testFieldID:         txID,
		testFieldPlace:      "",
		testFieldNote:       "",
		"tags":              "",
		testFieldDeletedAt:  nil,
		testFieldCategoryID: nil,
	} {
		got, exists := validated.Fields[field]
		if !exists {
			t.Errorf("missing populated field %q", field)

			continue
		}

		if got != want {
			t.Errorf("field %q = %#v, want %#v", field, got, want)
		}
	}
}
