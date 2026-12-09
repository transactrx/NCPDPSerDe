package claimserializer

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/transactrx/NCPDPSerDe/pkg/dynamic"
	"github.com/transactrx/NCPDPSerDe/pkg/ncpdp"
	reflectionutils "github.com/transactrx/NCPDPSerDe/pkg/reflectionUtils"
	"github.com/transactrx/NCPDPSerDe/pkg/serde"
)

// Serialize claim
func Serialize[V any](claim *V) (string, error) {
	if claim == nil {
		return serde.Empty, fmt.Errorf("'claim' parameter is nil")
	}

	claimType := reflect.TypeOf(claim)
	claimObjectRef := reflect.ValueOf(claim)

	builder := strings.Builder{}

	// Build header
	rawHdr, err := buildHeader(claimType, claimObjectRef)
	if err != nil {
		return serde.Empty, err
	}
	builder.WriteString(rawHdr)

	// The transmission version drives group-separator omission below and
	// version-scoped field emission during segment building. An unknown or
	// blank version resolves to Empty, which ranks oldest (D0-era behavior).
	version := ncpdp.DetectTransmissionVersion(rawHdr)

	// Build shared segments
	rawSegs, err := buildSegments(claimType, claimObjectRef, version)
	if err != nil {
		return serde.Empty, err
	}
	builder.WriteString(rawSegs)

	// Build groups. vEB+ versions (e.g. F6) eliminated the group separator and
	// allow only a single transaction per transmission.
	rawGrps, err := buildGroups(claimType, claimObjectRef, version)
	if err != nil {
		return serde.Empty, err
	}
	builder.WriteString(rawGrps)

	return builder.String(), nil
}

// Build raw header.
func buildHeader(structType reflect.Type, structVal reflect.Value) (string, error) {
	headerField, attr, err := serde.GetHeaderField(structType)
	if err != nil {
		return serde.Empty, err
	}

	if headerField == nil {
		return serde.Empty, fmt.Errorf("header is null")
	}

	if attr.Serializer == serde.Empty {
		return serde.Empty, fmt.Errorf("serializer undefined for header")
	}

	// Get header field object reference
	baseVal := reflectionutils.GetElementValue(structVal)
	headerValue := baseVal.FieldByName(headerField.Name)

	// Run the build method on a copy of the header: it writes the rebuilt
	// RawValue back into the struct it is called on, and Serialize must not
	// mutate its input — concurrent serializations of one shared object race
	// on that write.
	headerCopy := reflect.New(headerValue.Type()).Elem()
	headerCopy.Set(headerValue)

	serMethod, err := serde.GetMethod(headerCopy, attr.Serializer)
	if err != nil {
		return serde.Empty, err
	}

	serMethod.Call([]reflect.Value{})

	rawField := headerCopy.FieldByName(attr.RawField)
	if !rawField.IsValid() {
		return serde.Empty, fmt.Errorf("raw field not found in header definition")
	}

	return rawField.String(), nil
}

// Build raw groups. version marks a vEB+ transmission, which omits group
// separators (and is threaded on to segment building for version-scoped fields).
func buildGroups(structType reflect.Type, structVal reflect.Value, version string) (string, error) {
	baseType := reflectionutils.GetElementType(structType)
	baseVal := reflectionutils.GetElementValue(structVal)

	// Find the slice field with the group tag (if present)
	groupField, err := serde.GetGroupSlice(baseType)
	if err != nil {
		return serde.Empty, nil
	}

	if groupField == nil {
		return serde.Empty, nil
	}

	groupSlice := baseVal.FieldByName(groupField.Name)

	if ncpdp.OmitsGroupSeparator(version) && groupSlice.Len() > 1 {
		return serde.Empty, fmt.Errorf("NCPDP versions without group separators (vEB and higher) allow a single transaction per transmission; found %d claim groups", groupSlice.Len())
	}

	builder := strings.Builder{}

	for i := 0; i < groupSlice.Len(); i++ {
		groupElement := groupSlice.Index(i)

		rawSegs, err := buildSegments(groupElement.Type(), groupElement, version)
		if err != nil {
			return serde.Empty, err
		}

		if !ncpdp.OmitsGroupSeparator(version) {
			builder.WriteByte(ncpdp.GROUP)
		}
		builder.WriteString(rawSegs)
	}

	return builder.String(), nil
}

// Build raw segments. version is threaded through so version-scoped fields
// (sinceVersion tag) are omitted from older transmissions.
func buildSegments(structType reflect.Type, structVal reflect.Value, version string) (string, error) {
	baseType := reflectionutils.GetElementType(structType)
	baseVal := reflectionutils.GetElementValue(structVal)

	// Get segment info using the order as the key
	segmentMap, err := serde.GetSegmentDefinitionByOrder(baseType)
	if err != nil {
		return serde.Empty, err
	}

	// Sort segmentKeys by order
	segmentKeys := make([]int, 0, len(segmentMap))

	for k := range segmentMap {
		segmentKeys = append(segmentKeys, k)
	}
	slices.Sort(segmentKeys)

	builder := strings.Builder{}

	for _, segmentOrder := range segmentKeys {
		segmentDef := segmentMap[segmentOrder]
		segmentVal := baseVal.FieldByName(segmentDef.Field.Name)

		switch segmentVal.Kind() {
		case reflect.Slice:
			for i := 0; i < segmentVal.Len(); i++ {
				sliceItemVal := segmentVal.Index(i)

				raw, err := buildSegment(sliceItemVal.Type(), sliceItemVal, segmentDef.Tag.Code, version)
				if err != nil {
					return serde.Empty, err
				}
				builder.WriteString(raw)
			}

		default:
			raw, err := buildSegment(segmentDef.Field.Type, segmentVal, segmentDef.Tag.Code, version)
			if err != nil {
				return serde.Empty, err
			}
			builder.WriteString(raw)
		}
	}

	return builder.String(), nil
}

// Build individual raw segment. segmentCode is the code from the struct's
// segment tag (e.g. AM04); it is used to auto-populate the segment identifier
// when the caller did not supply SegmentId.
func buildSegment(structType reflect.Type, structVal reflect.Value, segmentCode, version string) (string, error) {
	baseType := reflectionutils.GetElementType(structType)
	baseVal := reflectionutils.GetElementValue(structVal)

	isDynamicSegment := false

	switch baseVal.Interface().(type) {
	case dynamic.DynamicStruct:
		ds, _ := baseVal.Interface().(dynamic.DynamicStruct)
		if ds.DynamicType == nil || ds.Value == nil {
			return serde.Empty, fmt.Errorf("dynamic segment is missing type information and cannot be serialized")
		}
		baseType = reflectionutils.GetElementType(ds.DynamicType)
		baseVal = reflectionutils.GetElementValue(reflect.ValueOf(ds.Value))
		isDynamicSegment = true
	}

	builder := strings.Builder{}
	builder.WriteByte(ncpdp.SEGMENT)

	// Build map of fields and contents
	rawFieldMap, err := buildFieldMap(baseType, baseVal, nil, noItemIndex, version)
	if err != nil {
		return builder.String(), err
	}

	// Inject the segment identifier when SegmentId.Id was not supplied. Field
	// orders from tags are always > 0, so key 0 sorts first without clashing.
	if strings.HasPrefix(segmentCode, ncpdp.SEGMENT_FIELD_ID) && segmentIdValue(baseVal) == nil {
		rawFieldMap[0] = fmt.Sprintf("%c%v", ncpdp.FIELD, segmentCode)
	}

	// Sort keys by order
	fieldKeys := make([]int, 0, len(rawFieldMap))

	for k := range rawFieldMap {
		fieldKeys = append(fieldKeys, k)
	}
	slices.Sort(fieldKeys)

	// Append values in order
	for _, fieldOrder := range fieldKeys {
		fieldVal, ok := rawFieldMap[fieldOrder]
		if ok {
			builder.WriteString(fieldVal)
		}
	}

	// Exclude empty segments: an untouched typed segment renders as nothing
	// but its injected identifier. A dynamic segment is never excluded — it
	// only exists because those bytes were actually received, however short,
	// and dropping it would leave output the parser itself refuses.
	rawSegment := builder.String()
	if !isDynamicSegment && len(rawSegment) <= 6 {
		return serde.Empty, nil
	}

	return rawSegment, nil
}

// SegmentId.Id value of a segment struct, or nil when absent/not supplied.
func segmentIdValue(baseVal reflect.Value) *string {
	if baseVal.Kind() != reflect.Struct {
		return nil
	}

	field := baseVal.FieldByName("SegmentId")
	if !field.IsValid() {
		return nil
	}

	segId, ok := field.Interface().(ncpdp.SegmentId)
	if !ok {
		return nil
	}

	return segId.Id
}

// noItemIndex indicates the struct being serialized is not an element of a
// repeating slice, so per-item counters fall back to their supplied values.
const noItemIndex = -1

func buildFieldMap(structType reflect.Type, structVal reflect.Value, skipCodes map[string]bool, itemIndex int, version string) (map[int]string, error) {
	baseType := reflectionutils.GetElementType(structType)
	baseVal := reflectionutils.GetElementValue(structVal)

	switch baseVal.Interface().(type) {
	case dynamic.DynamicStruct:
		ds, _ := baseVal.Interface().(dynamic.DynamicStruct)
		if ds.DynamicType == nil || ds.Value == nil {
			return nil, fmt.Errorf("dynamic field is missing type information and cannot be serialized")
		}
		baseType = reflectionutils.GetElementType(ds.DynamicType)
		baseVal = reflectionutils.GetElementValue(reflect.ValueOf(ds.Value))
	}

	// Codes already emitted by populated repeating slices suppress their scalar
	// counterparts so dual-mapped fields (D0 scalar + F6 repeating slice) are
	// not serialized twice.
	skipCodes = mergeSliceFieldCodes(baseType, baseVal, skipCodes, version)

	rawFieldMap := make(map[int]string)

	for i := 0; i < baseType.NumField(); i++ {
		fieldResult, err := buildFieldMapEntries(baseType.Field(i), baseVal, skipCodes, itemIndex, version)
		if err != nil {
			return rawFieldMap, err
		}

		for k, v := range fieldResult {
			rawFieldMap[k] = v
		}
	}

	return rawFieldMap, nil
}

// buildFieldMapEntries serializes a single struct field into raw field map
// entries, deriving countfor-tagged counter values automatically.
func buildFieldMapEntries(field reflect.StructField, baseVal reflect.Value, skipCodes map[string]bool, itemIndex int, version string) (map[int]string, error) {
	fieldAttribute, err := serde.GetFieldAttribute(field.Tag.Get(serde.FieldTag))
	if err != nil {
		return nil, err
	}

	// A dynamically generated field encodes its code and order losslessly in
	// its NAME (Field_<mangled code>_<order>); the struct tag carries the raw
	// code, which garbage codes containing tag syntax (quotes, commas) can
	// corrupt into a code-less, order-less attribute that silently drops the
	// field. The name is authoritative for dynamic fields.
	if code, order, ok := dynamic.ParseFieldName(field.Name); ok {
		fieldAttribute.Code = code
		fieldAttribute.Order = order
	}

	// Omit fields scoped to a newer version than the one being serialized. This
	// stops F6-only repeating-group counters (e.g. KR, RR) — whose backing
	// slices are dual-mapped from D0 scalars and are therefore always non-empty
	// — from being auto-derived into a D0 message.
	if fieldOmittedForVersion(&fieldAttribute, version) {
		return nil, nil
	}

	if fieldAttribute.CountFor != serde.Empty {
		// The derived count always wins over a supplied value: a received
		// count that contradicts the actual occurrences (trading partners do
		// send e.g. UF=11 over 5 additional messages) is deliberately
		// corrected, and an omitted required count (UH/FQ sent with no UF) is
		// supplied, so rebuilt messages are internally consistent.
		if count, ok := derivedCount(baseVal, &fieldAttribute, itemIndex, version); ok {
			if count == 0 {
				return nil, nil
			}
			return buildCountField(fieldAttribute, count, skipCodes, version)
		}
		// No derivable count (empty slice, or a per-item counter outside a
		// slice): fall through and serialize any supplied value as usual.
	}

	return buildStructField(field.Type, baseVal.FieldByName(field.Name), &fieldAttribute, skipCodes, itemIndex, version)
}

// fieldOmittedForVersion reports whether a field must be skipped because it is
// scoped (via the sinceVersion tag) to a newer NCPDP version than the one
// being serialized. Version ordering comes from ncpdp.VersionAtLeast, so a
// field scoped to F6 is emitted for F6 and every later version.
//
// Only code-bearing fields are gated. A code-less sinceVersion tag (used on
// repeating-group slices like Patient.Ids) is metadata for reflection-based
// consumers: dual-mapped groups carry D0 data — the scalar's codes are written
// from the slice (see mergeSliceFieldCodes) — so skipping the slice would drop
// D0 fields. F6-only leaves inside such groups carry their own tag.
func fieldOmittedForVersion(attr *serde.FieldAttribute, version string) bool {
	return attr != nil && attr.Code != serde.Empty && attr.SinceVersion != serde.Empty &&
		!ncpdp.VersionAtLeast(version, attr.SinceVersion)
}

// buildCountField renders a derived counter value as a raw field map entry,
// honoring skipCodes like any other field.
func buildCountField(fieldAttribute serde.FieldAttribute, count int, skipCodes map[string]bool, version string) (map[int]string, error) {
	if skipCodes[fieldAttribute.Code] {
		return nil, nil
	}

	rawField, err := buildField(fieldAttribute, reflect.ValueOf(count), version)
	if err != nil {
		return nil, err
	}

	return map[int]string{fieldAttribute.Order: rawField}, nil
}

// derivedCount resolves the automatic value for a countfor-tagged field: the number of items present in the named
// sibling slice, or the element's 1-based position among them for countfor=index. ok is false when no value can be
// derived, e.g. the slice is empty (a supplied count may still be meaningful for dual-mapped D0 scalar fields). A
// count of 0 with ok true means every item was removed, so the counter must be omitted rather than fall back to a
// supplied value that still counts the removed items.
func derivedCount(baseVal reflect.Value, fieldAttribute *serde.FieldAttribute, itemIndex int,
	version string) (int, bool) {

	if fieldAttribute.CountFor == serde.CountForIndex {
		if itemIndex == noItemIndex {
			return 0, false
		}
		return itemIndex + 1, true
	}

	sliceVal := baseVal.FieldByName(fieldAttribute.CountFor)
	if !sliceVal.IsValid() || sliceVal.Kind() != reflect.Slice || sliceVal.Len() == 0 {
		return 0, false
	}

	return presentItemCount(sliceVal, version), true
}

// Union of skipCodes and the field codes contained in slice fields with items present.
func mergeSliceFieldCodes(baseType reflect.Type, baseVal reflect.Value, skipCodes map[string]bool,
	version string) map[string]bool {

	var merged map[string]bool

	for i := 0; i < baseType.NumField(); i++ {
		field := baseType.Field(i)

		if field.Type.Kind() != reflect.Slice {
			continue
		}

		fieldVal := baseVal.FieldByName(field.Name)
		if !fieldVal.IsValid() || presentItemCount(fieldVal, version) == 0 {
			continue
		}

		if merged == nil {
			merged = make(map[string]bool, len(skipCodes))
			for k := range skipCodes {
				merged[k] = true
			}
		}

		for code := range fieldCodesForType(field.Type.Elem()) {
			merged[code] = true
		}
	}

	if merged == nil {
		return skipCodes
	}

	return merged
}

var fieldCodesCache sync.Map

// Cached set of field tag codes for a struct type. The returned map must not be modified.
func fieldCodesForType(structType reflect.Type) map[string]bool {
	structType = reflectionutils.GetElementType(structType)
	if structType.Kind() != reflect.Struct {
		return nil
	}

	if cached, ok := fieldCodesCache.Load(structType); ok {
		return cached.(map[string]bool)
	}

	codes := map[string]bool{}
	collectFieldCodes(structType, codes)
	fieldCodesCache.Store(structType, codes)

	return codes
}

// Collect all field tag codes defined on a struct type, recursing into nested structs.
func collectFieldCodes(structType reflect.Type, codes map[string]bool) {
	structType = reflectionutils.GetElementType(structType)
	if structType.Kind() != reflect.Struct {
		return
	}

	for i := 0; i < structType.NumField(); i++ {
		field := structType.Field(i)

		tag := field.Tag.Get(serde.FieldTag)
		if tag != serde.Empty {
			attr, err := serde.GetFieldAttribute(tag)
			if err == nil && attr.Code != serde.Empty {
				codes[attr.Code] = true
			}
		}

		switch field.Type.Kind() {
		case reflect.Struct:
			collectFieldCodes(field.Type, codes)
		case reflect.Pointer:
			if field.Type.Elem().Kind() == reflect.Struct {
				collectFieldCodes(field.Type.Elem(), codes)
			}
		}
	}
}

func buildStructField(ft reflect.Type, fieldVal reflect.Value, fieldAttribute *serde.FieldAttribute, skipCodes map[string]bool, itemIndex int, version string) (map[int]string, error) {
	switch ft.Kind() {
	case reflect.Struct:
		return buildFieldMap(ft, fieldVal, skipCodes, itemIndex, version)

	case reflect.Pointer:
		return buildPointerField(ft, fieldVal, fieldAttribute, skipCodes, itemIndex, version)

	case reflect.Slice, reflect.Array:
		return buildSliceField(fieldVal, version)

	default:
		return buildScalarField(fieldVal, fieldAttribute, skipCodes, version)
	}
}

func buildPointerField(ft reflect.Type, fieldVal reflect.Value, fieldAttribute *serde.FieldAttribute, skipCodes map[string]bool, itemIndex int, version string) (map[int]string, error) {
	if fieldAttribute == nil || fieldAttribute.Order <= 0 {
		return buildStructField(ft.Elem(), fieldVal.Elem(), fieldAttribute, skipCodes, itemIndex, version)
	}

	rawFieldMap := make(map[int]string)

	if fieldVal.IsNil() || skipCodes[fieldAttribute.Code] {
		return rawFieldMap, nil
	}

	rawField, err := buildField(*fieldAttribute, fieldVal.Elem(), version)
	if err != nil {
		return rawFieldMap, err
	}

	rawFieldMap[fieldAttribute.Order] = rawField

	return rawFieldMap, nil
}

func buildSliceField(fieldVal reflect.Value, version string) (map[int]string, error) {
	rawFieldMap := make(map[int]string)

	builder := strings.Builder{}
	order := math.MaxInt
	itemIndex := 0

	for i := 0; i < fieldVal.Len(); i++ {
		element := fieldVal.Index(i)
		if !itemHasValue(element, version) {
			continue
		}

		fm, err := buildFieldMap(element.Type(), element, nil, itemIndex, version)
		if err != nil {
			return rawFieldMap, err
		}
		itemIndex++

		elementOrder := writeSortedFieldMap(&builder, fm)
		if elementOrder < order {
			order = elementOrder
		}
	}

	rawString := builder.String()
	if rawString != serde.Empty {
		rawFieldMap[order] = rawString
	}

	return rawFieldMap, nil
}

// presentItemCount counts the items of a repeating slice that hold a value.
func presentItemCount(sliceVal reflect.Value, version string) int {
	count := 0
	for i := 0; i < sliceVal.Len(); i++ {
		if itemHasValue(sliceVal.Index(i), version) {
			count++
		}
	}
	return count
}

var dynamicStructType = reflect.TypeOf(dynamic.DynamicStruct{})

// itemHasValue reports whether a repeating item would write any field other than its counters. An item whose fields
// are all nil is how a caller removes it, the same way a nil field is left out, so it is not counted, numbered or
// written; a field set to an empty value ("" or 0) keeps its item. Counters are ignored because a parsed item keeps
// them after its values are cleared, which would otherwise make it impossible to remove.
func itemHasValue(item reflect.Value, version string) bool {
	baseVal := reflectionutils.GetElementValue(item)

	// Comparing the type before calling Interface() keeps every non-dynamic item from being copied to the heap on
	// each walk.
	if baseVal.IsValid() && baseVal.Type() == dynamicStructType {
		ds := baseVal.Interface().(dynamic.DynamicStruct)
		if ds.DynamicType == nil || ds.Value == nil {
			return true
		}
		baseVal = reflectionutils.GetElementValue(reflect.ValueOf(ds.Value))
	}

	if baseVal.Kind() != reflect.Struct {
		return false
	}

	for i := 0; i < baseVal.NumField(); i++ {
		field := baseVal.Type().Field(i)

		attr, err := serde.GetFieldAttribute(field.Tag.Get(serde.FieldTag))
		if err != nil {
			return true
		}
		if code, order, ok := dynamic.ParseFieldName(field.Name); ok {
			attr.Code = code
			attr.Order = order
		}

		if attr.CountFor != serde.Empty || fieldOmittedForVersion(&attr, version) {
			continue
		}

		if fieldHasValue(baseVal.Field(i), &attr, version) {
			return true
		}
	}

	return false
}

// fieldHasValue reports whether a field would be written, without building it. It mirrors how buildStructField,
// buildPointerField, buildScalarField and buildField decide what to write: if those rules change and this does not,
// counters will count items that write nothing, or drop items that still hold values.
func fieldHasValue(fieldVal reflect.Value, attr *serde.FieldAttribute, version string) bool {
	switch fieldVal.Kind() {
	case reflect.Struct:
		return itemHasValue(fieldVal, version)

	case reflect.Pointer:
		if fieldVal.IsNil() {
			return false
		}
		if attr.Order <= 0 {
			return itemHasValue(fieldVal.Elem(), version)
		}
		if t, ok := fieldVal.Interface().(*time.Time); ok {
			return !t.IsZero()
		}
		return true

	case reflect.Slice, reflect.Array:
		return presentItemCount(fieldVal, version) > 0

	default:
		return attr.Order > 0
	}
}

// writeSortedFieldMap appends the map values to the builder in order and
// returns the lowest order present (math.MaxInt when the map is empty).
func writeSortedFieldMap(builder *strings.Builder, fm map[int]string) int {
	fmKeys := make([]int, 0, len(fm))
	for k := range fm {
		fmKeys = append(fmKeys, k)
	}

	slices.Sort(fmKeys)

	for _, fmOrder := range fmKeys {
		builder.WriteString(fm[fmOrder])
	}

	if len(fmKeys) == 0 {
		return math.MaxInt
	}

	return fmKeys[0]
}

func buildScalarField(fieldVal reflect.Value, fieldAttribute *serde.FieldAttribute, skipCodes map[string]bool, version string) (map[int]string, error) {
	rawFieldMap := make(map[int]string)

	if fieldAttribute == nil || fieldAttribute.Order <= 0 || skipCodes[fieldAttribute.Code] {
		return rawFieldMap, nil
	}

	rawField, err := buildField(*fieldAttribute, fieldVal, version)
	if err != nil {
		return rawFieldMap, err
	}

	rawFieldMap[fieldAttribute.Order] = rawField

	return rawFieldMap, nil
}

// Build raw field. version resolves implied decimals that differ by NCPDP
// version (448-ED is 3 in D0, 7 in F6).
func buildField(fieldAttr serde.FieldAttribute, structVal reflect.Value, version string) (string, error) {
	baseVal := reflectionutils.GetElementValue(structVal)

	builder := strings.Builder{}

	switch baseVal.Interface().(type) {
	case int, int8, int16, int32, int64:
		builder.WriteByte(ncpdp.FIELD)
		builder.WriteString(fieldAttr.Code)
		builder.WriteString(strconv.FormatInt(int64(baseVal.Int()), 10))

	case uint, uint8, uint16, uint32, uint64:
		builder.WriteByte(ncpdp.FIELD)
		builder.WriteString(fieldAttr.Code)
		builder.WriteString(strconv.FormatUint(uint64(baseVal.Uint()), 10))

	case float32, float64:
		builder.WriteByte(ncpdp.FIELD)
		builder.WriteString(fieldAttr.Code)
		fs := serde.NewVersionedFieldSettings(fieldAttr, version)
		rawVal := ""
		if fs.Overpunch {
			rawVal = fs.Sign(baseVal.Interface())
		} else {
			rawVal = fs.ToImpliedDecimalString(baseVal.Interface())
		}
		builder.WriteString(rawVal)

	case time.Time:
		if baseVal.IsZero() {
			return serde.Empty, nil
		}
		builder.WriteByte(ncpdp.FIELD)
		builder.WriteString(fieldAttr.Code)
		t := baseVal.Interface().(time.Time)
		builder.WriteString(t.Format(fieldAttr.Format))

	default:
		builder.WriteByte(ncpdp.FIELD)
		builder.WriteString(fieldAttr.Code)
		builder.WriteString(baseVal.String())
	}

	return builder.String(), nil
}
