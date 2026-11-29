package sync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Entity names supported by the sync protocol.
const (
	EntityProfiles     = "profiles"
	EntityCategories   = "categories"
	EntityTransactions = "transactions"
	EntityBudgets      = "budgets"
	EntityLimits       = "limits"
	EntityPeriodRules  = "period_rules"
)

const (
	fieldID           = "id"
	fieldCreatedAt    = "created_at"
	fieldUpdatedAt    = "updated_at"
	fieldDeletedAt    = "deleted_at"
	maxSafeFloatInt64 = 1 << 53
)

// FieldType describes the wire type of an entity field in contracts/sync/*.json.
type FieldType int

const (
	// FieldTypeUnknown is the zero sentinel for an unspecified field type.
	FieldTypeUnknown FieldType = iota
	// FieldTypeUUID represents a canonical hyphenated UUID string.
	FieldTypeUUID
	// FieldTypeString represents a JSON string.
	FieldTypeString
	// FieldTypeInteger represents a whole JSON integer (no decimals or exponents).
	FieldTypeInteger
	// FieldTypeBoolean represents a JSON boolean.
	FieldTypeBoolean
	// FieldTypeTimestamp represents an RFC 3339 timestamp string.
	FieldTypeTimestamp
	// FieldTypeEnum represents a string restricted to a fixed set of values.
	FieldTypeEnum
)

// String returns the contract type name for t.
func (t FieldType) String() string {
	switch t {
	case FieldTypeUnknown:
		return "unknown"
	case FieldTypeUUID:
		return "uuid"
	case FieldTypeString:
		return "string"
	case FieldTypeInteger:
		return "integer"
	case FieldTypeBoolean:
		return "boolean"
	case FieldTypeTimestamp:
		return "timestamp"
	case FieldTypeEnum:
		return "enum"
	default:
		return "unknown"
	}
}

// FieldSpec defines validation metadata for a single entity field.
type FieldSpec struct {
	Type       FieldType
	IsNullable bool
	HasDefault bool
	Default    any
	Values     []string
	RefEntity  string
}

// EntitySpec defines all accepted fields for a synced entity.
type EntitySpec struct {
	Name   string
	Fields map[string]FieldSpec
}

// EntityRef represents a validated foreign-key reference to another entity record.
type EntityRef struct {
	Field  string
	Entity string
	ID     string
}

// ValidatedPatch holds normalized field values ready for merging and references to verify.
type ValidatedPatch struct {
	Fields     map[string]any
	References []EntityRef
}

// Patch is a map of field names to values decoded with json.Number preservation.
type Patch map[string]any

// UnmarshalJSON decodes a JSON object while preserving numeric literals as json.Number
// so integer validation can distinguish 1 from 1.0 or 1.5.
func (p *Patch) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return err
	}

	*p = m

	return nil
}

// LookupEntity returns a defensive copy of the schema specification for entity.
func LookupEntity(name string) (EntitySpec, bool) {
	spec, ok := entityRegistry[name]
	if !ok {
		return EntitySpec{}, false
	}

	return cloneEntitySpec(spec), true
}

// AllEntities returns a defensive copy of every registered entity specification.
func AllEntities() map[string]EntitySpec {
	out := make(map[string]EntitySpec, len(entityRegistry))
	for name, spec := range entityRegistry {
		out[name] = cloneEntitySpec(spec)
	}

	return out
}

func cloneEntitySpec(spec EntitySpec) EntitySpec {
	fields := make(map[string]FieldSpec, len(spec.Fields))
	for k, f := range spec.Fields {
		f.Values = slices.Clone(f.Values)
		fields[k] = f
	}

	return EntitySpec{
		Name:   spec.Name,
		Fields: fields,
	}
}

func baseSyncFields() map[string]FieldSpec {
	return map[string]FieldSpec{
		fieldID:        {Type: FieldTypeUUID},
		fieldCreatedAt: {Type: FieldTypeTimestamp},
		fieldUpdatedAt: {Type: FieldTypeTimestamp},
		fieldDeletedAt: {Type: FieldTypeTimestamp, IsNullable: true},
	}
}

func withFields(extra map[string]FieldSpec) map[string]FieldSpec {
	fields := baseSyncFields()
	maps.Copy(fields, extra)

	return fields
}

var entityRegistry = map[string]EntitySpec{
	EntityProfiles: {
		Name: EntityProfiles,
		Fields: withFields(map[string]FieldSpec{
			"payday":             {Type: FieldTypeInteger},
			"onboarded_at":       {Type: FieldTypeTimestamp, IsNullable: true},
			"pockets_intro_seen": {Type: FieldTypeBoolean, HasDefault: true, Default: false},
		}),
	},
	EntityCategories: {
		Name: EntityCategories,
		Fields: withFields(map[string]FieldSpec{
			"emoji":      {Type: FieldTypeString},
			"name":       {Type: FieldTypeString},
			"kind":       {Type: FieldTypeEnum, Values: []string{"expense", "income"}},
			"sort_order": {Type: FieldTypeInteger, HasDefault: true, Default: int64(0)},
			"is_payday":  {Type: FieldTypeBoolean, HasDefault: true, Default: false},
		}),
	},
	EntityTransactions: {
		Name: EntityTransactions,
		Fields: withFields(map[string]FieldSpec{
			"amount":      {Type: FieldTypeInteger},
			"category_id": {Type: FieldTypeUUID, IsNullable: true, RefEntity: EntityCategories},
			"place":       {Type: FieldTypeString, HasDefault: true, Default: ""},
			"note":        {Type: FieldTypeString, HasDefault: true, Default: ""},
			"tags":        {Type: FieldTypeString, HasDefault: true, Default: ""},
			"at":          {Type: FieldTypeTimestamp},
		}),
	},
	EntityBudgets: {
		Name: EntityBudgets,
		Fields: withFields(map[string]FieldSpec{
			"period_start": {Type: FieldTypeTimestamp},
			"period_end":   {Type: FieldTypeTimestamp},
			"amount":       {Type: FieldTypeInteger, IsNullable: true},
		}),
	},
	EntityLimits: {
		Name: EntityLimits,
		Fields: withFields(map[string]FieldSpec{
			"category_id":  {Type: FieldTypeUUID, RefEntity: EntityCategories},
			"period_start": {Type: FieldTypeTimestamp},
			"period_end":   {Type: FieldTypeTimestamp},
			"amount":       {Type: FieldTypeInteger, IsNullable: true},
		}),
	},
	EntityPeriodRules: {
		Name: EntityPeriodRules,
		Fields: withFields(map[string]FieldSpec{
			"effective_from": {Type: FieldTypeTimestamp},
			"mode":           {Type: FieldTypeEnum, Values: []string{"calendar", "payday"}},
			"payday_day":     {Type: FieldTypeInteger},
			"shift": {
				Type:       FieldTypeEnum,
				HasDefault: true,
				Default:    "none",
				Values:     []string{"none", "previousWorkday"},
			},
		}),
	},
}

// ValidatePatch validates a mutation's record ID and patch fields against spec.
// When isNew is true, every non-nullable field without a default (other than id) must be
// present, and omitted defaults/nullable fields are populated for initial record storage.
func ValidatePatch(
	spec EntitySpec,
	recordID string,
	userID uuid.UUID,
	patch map[string]any,
	isNew bool,
) (ValidatedPatch, error) {
	parsedID, err := parseStrictUUID(recordID)
	if err != nil {
		return ValidatedPatch{}, errors.New("invalid record id")
	}

	if spec.Name == EntityProfiles && parsedID != userID {
		return ValidatedPatch{}, errors.New("profile id must match user id")
	}

	if len(patch) == 0 {
		return ValidatedPatch{}, errors.New("patch must not be empty")
	}

	normalized := make(map[string]any, len(patch))
	refs := []EntityRef{}

	for _, field := range slices.Sorted(maps.Keys(patch)) {
		fspec, ok := spec.Fields[field]
		if !ok {
			return ValidatedPatch{}, fmt.Errorf("unknown field %q", field)
		}

		val, ref, valErr := validatePatchEntry(field, recordID, fspec, patch[field])
		if valErr != nil {
			return ValidatedPatch{}, valErr
		}

		if ref != nil {
			refs = append(refs, *ref)
		}

		normalized[field] = val
	}

	if isNew {
		if err := populateNewRecordFields(spec, recordID, normalized); err != nil {
			return ValidatedPatch{}, err
		}
	}

	return ValidatedPatch{
		Fields:     normalized,
		References: refs,
	}, nil
}

func validatePatchEntry(
	field string,
	recordID string,
	fspec FieldSpec,
	rawVal any,
) (any, *EntityRef, error) {
	if rawVal == nil {
		if !fspec.IsNullable {
			return nil, nil, fmt.Errorf("field %q cannot be null", field)
		}

		return nil, nil, nil
	}

	val, err := validateFieldValue(field, fspec, rawVal)
	if err != nil {
		return nil, nil, err
	}

	if field == fieldID && val != recordID {
		return nil, nil, errors.New("patch id must match mutation id")
	}

	var ref *EntityRef

	if fspec.RefEntity != "" {
		if refID, ok := val.(string); ok {
			ref = &EntityRef{
				Field:  field,
				Entity: fspec.RefEntity,
				ID:     refID,
			}
		}
	}

	return val, ref, nil
}

func populateNewRecordFields(spec EntitySpec, recordID string, normalized map[string]any) error {
	normalized[fieldID] = recordID

	for _, field := range slices.Sorted(maps.Keys(spec.Fields)) {
		if _, present := normalized[field]; present {
			continue
		}

		fspec := spec.Fields[field]
		switch {
		case fspec.HasDefault:
			normalized[field] = fspec.Default
		case fspec.IsNullable:
			normalized[field] = nil
		default:
			return fmt.Errorf("missing required field %q", field)
		}
	}

	return nil
}

func validateFieldValue(field string, spec FieldSpec, raw any) (any, error) {
	switch spec.Type {
	case FieldTypeUUID:
		return validateUUIDField(field, raw)
	case FieldTypeString:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("field %q must be a string", field)
		}

		return s, nil
	case FieldTypeInteger:
		return validateIntegerField(field, raw)
	case FieldTypeBoolean:
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("field %q must be a boolean", field)
		}

		return b, nil
	case FieldTypeTimestamp:
		return validateTimestampField(field, raw)
	case FieldTypeEnum:
		return validateEnumField(field, spec.Values, raw)
	case FieldTypeUnknown:
		return nil, fmt.Errorf("field %q has unsupported type", field)
	default:
		return nil, fmt.Errorf("field %q has unsupported type", field)
	}
}

func validateUUIDField(field string, raw any) (string, error) {
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("field %q must be a uuid string", field)
	}

	if _, err := parseStrictUUID(s); err != nil {
		return "", fmt.Errorf("field %q must be a valid uuid", field)
	}

	return s, nil
}

func validateIntegerField(field string, raw any) (int64, error) {
	switch v := raw.(type) {
	case json.Number:
		s := v.String()
		if strings.ContainsAny(s, ".eE") {
			return 0, fmt.Errorf("field %q must be an integer", field)
		}

		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("field %q must be an integer", field)
		}

		return n, nil
	case int:
		return int64(v), nil
	case int64:
		return v, nil
	case int32:
		return int64(v), nil
	case float64:
		if !isExactSafeFloatInt(v) {
			return 0, fmt.Errorf("field %q must be an integer", field)
		}

		return int64(v), nil
	default:
		return 0, fmt.Errorf("field %q must be an integer", field)
	}
}

func isExactSafeFloatInt(v float64) bool {
	if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
		return false
	}

	return v >= -maxSafeFloatInt64 && v <= maxSafeFloatInt64
}

func validateTimestampField(field string, raw any) (string, error) {
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("field %q must be a timestamp string", field)
	}

	if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
		return "", fmt.Errorf("field %q must be an rfc3339 timestamp", field)
	}

	return s, nil
}

func validateEnumField(field string, allowed []string, raw any) (string, error) {
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("field %q must be a string", field)
	}

	if !slices.Contains(allowed, s) {
		return "", fmt.Errorf("field %q has invalid value %q", field, s)
	}

	return s, nil
}

func parseStrictUUID(raw string) (uuid.UUID, error) {
	if len(raw) != 36 {
		return uuid.Nil, errors.New("invalid uuid length")
	}

	parsed, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, err
	}

	if !strings.EqualFold(parsed.String(), raw) {
		return uuid.Nil, errors.New("invalid uuid format")
	}

	return parsed, nil
}
