package sync_test

import (
	"maps"
	"reflect"
	"testing"

	mibusync "github.com/choiruladamm/mibu/apps/backend/internal/sync"
)

type mergeTestCase struct {
	name         string
	existingData map[string]any
	existingSync map[string]int64
	patch        map[string]any
	syncID       int64
	wantData     map[string]any
	wantSync     map[string]int64
}

func runMergeCases(t *testing.T, cases []mergeTestCase) {
	t.Helper()

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			origData := maps.Clone(tt.existingData)
			origSync := maps.Clone(tt.existingSync)

			gotData, gotSync := mibusync.MergePatch(tt.existingData, tt.existingSync, tt.patch, tt.syncID)

			if !reflect.DeepEqual(gotData, tt.wantData) {
				t.Errorf("data = %#v, want %#v", gotData, tt.wantData)
			}

			if !reflect.DeepEqual(gotSync, tt.wantSync) {
				t.Errorf("field_sync = %#v, want %#v", gotSync, tt.wantSync)
			}

			if !reflect.DeepEqual(tt.existingData, origData) {
				t.Errorf("existingData was mutated: got %#v, orig %#v", tt.existingData, origData)
			}

			if !reflect.DeepEqual(tt.existingSync, origSync) {
				t.Errorf("existingFieldSync was mutated: got %#v, orig %#v", tt.existingSync, origSync)
			}
		})
	}
}

func TestMergePatchFieldLWW(t *testing.T) {
	t.Parallel()

	runMergeCases(t, []mergeTestCase{
		{
			name:         "create from nil existing maps",
			existingData: nil,
			existingSync: nil,
			patch: map[string]any{
				testFieldID:        testTxUUID,
				testFieldAmount:    int64(-45000),
				testFieldDeletedAt: nil,
			},
			syncID: 1,
			wantData: map[string]any{
				testFieldID:        testTxUUID,
				testFieldAmount:    int64(-45000),
				testFieldDeletedAt: nil,
			},
			wantSync: map[string]int64{
				testFieldID:        1,
				testFieldAmount:    1,
				testFieldDeletedAt: 1,
			},
		},
		{
			name: "concurrent edits to different fields both survive",
			existingData: map[string]any{
				testFieldPlace: "warung lama",
				testFieldNote:  "makan siang",
			},
			existingSync: map[string]int64{
				testFieldPlace: 10,
				testFieldNote:  5,
			},
			patch: map[string]any{
				testFieldNote: "makan malam",
			},
			syncID: 11,
			wantData: map[string]any{
				testFieldPlace: "warung lama",
				testFieldNote:  "makan malam",
			},
			wantSync: map[string]int64{
				testFieldPlace: 10,
				testFieldNote:  11,
			},
		},
		{
			name:         "higher sync id wins on same field",
			existingData: map[string]any{testFieldAmount: int64(-45000)},
			existingSync: map[string]int64{testFieldAmount: 10},
			patch:        map[string]any{testFieldAmount: int64(-60000)},
			syncID:       12,
			wantData:     map[string]any{testFieldAmount: int64(-60000)},
			wantSync:     map[string]int64{testFieldAmount: 12},
		},
		{
			name:         "lower sync id does not overwrite newer field",
			existingData: map[string]any{testFieldAmount: int64(-60000), testFieldNote: "lama"},
			existingSync: map[string]int64{testFieldAmount: 15, testFieldNote: 5},
			patch:        map[string]any{testFieldAmount: int64(-45000), testFieldNote: "baru"},
			syncID:       12,
			wantData:     map[string]any{testFieldAmount: int64(-60000), testFieldNote: "baru"},
			wantSync:     map[string]int64{testFieldAmount: 15, testFieldNote: 12},
		},
	})
}

func TestMergePatchDeleteAndUndelete(t *testing.T) {
	t.Parallel()

	deletedTS := "2026-10-16T09:00:00Z"

	runMergeCases(t, []mergeTestCase{
		{
			name: "edit omitting deleted_at leaves deleted record deleted",
			existingData: map[string]any{
				testFieldNote:      "awal",
				testFieldDeletedAt: deletedTS,
			},
			existingSync: map[string]int64{
				testFieldNote:      1,
				testFieldDeletedAt: 10,
			},
			patch:  map[string]any{testFieldNote: "edit setelah hapus"},
			syncID: 11,
			wantData: map[string]any{
				testFieldNote:      "edit setelah hapus",
				testFieldDeletedAt: deletedTS,
			},
			wantSync: map[string]int64{
				testFieldNote:      11,
				testFieldDeletedAt: 10,
			},
		},
		{
			name: "explicit deleted_at nil undeletes record",
			existingData: map[string]any{
				testFieldNote:      "awal",
				testFieldDeletedAt: deletedTS,
			},
			existingSync: map[string]int64{
				testFieldNote:      1,
				testFieldDeletedAt: 10,
			},
			patch:  map[string]any{testFieldDeletedAt: nil},
			syncID: 12,
			wantData: map[string]any{
				testFieldNote:      "awal",
				testFieldDeletedAt: nil,
			},
			wantSync: map[string]int64{
				testFieldNote:      1,
				testFieldDeletedAt: 12,
			},
		},
	})
}
