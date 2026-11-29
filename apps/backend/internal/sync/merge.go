// Package sync implements offline-first push/pull synchronization with field-level merge.
package sync

import "maps"

// MergePatch applies patch to existingData using field-level last-writer-wins by syncID.
// Inputs are never mutated. Fields not present in patch are preserved as-is, so an edit
// that omits deleted_at leaves a deleted record deleted; passing deleted_at: nil undeletes.
func MergePatch(
	existingData map[string]any,
	existingFieldSync map[string]int64,
	patch map[string]any,
	syncID int64,
) (map[string]any, map[string]int64) {
	mergedData := make(map[string]any, len(existingData)+len(patch))
	maps.Copy(mergedData, existingData)

	mergedFieldSync := make(map[string]int64, len(existingFieldSync)+len(patch))
	maps.Copy(mergedFieldSync, existingFieldSync)

	for field, value := range patch {
		if prevSync, exists := mergedFieldSync[field]; exists && syncID < prevSync {
			continue
		}

		mergedData[field] = value
		mergedFieldSync[field] = syncID
	}

	return mergedData, mergedFieldSync
}
