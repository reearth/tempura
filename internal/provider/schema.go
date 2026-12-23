package provider

import (
	"fmt"

	"github.com/reearth/tempura/internal/gen/tfplugin5"
	"github.com/reearth/tempura/internal/gen/tfplugin6"
	"github.com/zclconf/go-cty/cty"
)

func schemaBlockToCtyTypeV5(block *tfplugin5.Schema_Block) cty.Type {
	if block == nil {
		return cty.EmptyObject
	}

	attrTypes := make(map[string]cty.Type)

	for _, attr := range block.Attributes {
		attrTypes[attr.Name] = schemaAttrTypeToCtyV5(attr.Type)
	}

	for _, nested := range block.BlockTypes {
		nestedType := schemaBlockToCtyTypeV5(nested.Block)
		switch nested.Nesting {
		case tfplugin5.Schema_NestedBlock_SINGLE, tfplugin5.Schema_NestedBlock_GROUP:
			attrTypes[nested.TypeName] = nestedType
		case tfplugin5.Schema_NestedBlock_LIST:
			attrTypes[nested.TypeName] = cty.List(nestedType)
		case tfplugin5.Schema_NestedBlock_SET:
			attrTypes[nested.TypeName] = cty.Set(nestedType)
		case tfplugin5.Schema_NestedBlock_MAP:
			attrTypes[nested.TypeName] = cty.Map(nestedType)
		}
	}

	return cty.Object(attrTypes)
}

func schemaAttrTypeToCtyV5(typeBytes []byte) cty.Type {
	if len(typeBytes) == 0 {
		return cty.DynamicPseudoType
	}

	var ty cty.Type
	if err := ty.UnmarshalJSON(typeBytes); err != nil {
		return cty.DynamicPseudoType
	}
	return ty
}

func schemaBlockToCtyTypeV6(block *tfplugin6.Schema_Block) cty.Type {
	if block == nil {
		return cty.EmptyObject
	}

	attrTypes := make(map[string]cty.Type)

	for _, attr := range block.Attributes {
		attrTypes[attr.Name] = schemaAttrToCtyV6(attr)
	}

	for _, nested := range block.BlockTypes {
		nestedType := schemaBlockToCtyTypeV6(nested.Block)
		switch nested.Nesting {
		case tfplugin6.Schema_NestedBlock_SINGLE, tfplugin6.Schema_NestedBlock_GROUP:
			attrTypes[nested.TypeName] = nestedType
		case tfplugin6.Schema_NestedBlock_LIST:
			attrTypes[nested.TypeName] = cty.List(nestedType)
		case tfplugin6.Schema_NestedBlock_SET:
			attrTypes[nested.TypeName] = cty.Set(nestedType)
		case tfplugin6.Schema_NestedBlock_MAP:
			attrTypes[nested.TypeName] = cty.Map(nestedType)
		}
	}

	return cty.Object(attrTypes)
}

func schemaAttrTypeToCtyV6(typeBytes []byte) cty.Type {
	if len(typeBytes) == 0 {
		return cty.DynamicPseudoType
	}

	var ty cty.Type
	if err := ty.UnmarshalJSON(typeBytes); err != nil {
		return cty.DynamicPseudoType
	}
	return ty
}

func schemaAttrToCtyV6(attr *tfplugin6.Schema_Attribute) cty.Type {
	if attr == nil {
		return cty.DynamicPseudoType
	}
	if attr.NestedType != nil {
		return schemaObjectToCtyV6(attr.NestedType)
	}
	return schemaAttrTypeToCtyV6(attr.Type)
}

func schemaObjectToCtyV6(obj *tfplugin6.Schema_Object) cty.Type {
	attrTypes := make(map[string]cty.Type)
	for _, attr := range obj.Attributes {
		attrTypes[attr.Name] = schemaAttrToCtyV6(attr)
	}
	elem := cty.Object(attrTypes)
	switch obj.Nesting {
	case tfplugin6.Schema_Object_SINGLE:
		return elem
	case tfplugin6.Schema_Object_LIST:
		return cty.List(elem)
	case tfplugin6.Schema_Object_SET:
		return cty.Set(elem)
	case tfplugin6.Schema_Object_MAP:
		return cty.Map(elem)
	default:
		return elem
	}
}

func mapToCtyValue(m map[string]any, schemaType cty.Type) (cty.Value, error) {
	if !schemaType.IsObjectType() {
		return cty.NilVal, fmt.Errorf("schema type must be object, got %s", schemaType.FriendlyName())
	}

	attrTypes := schemaType.AttributeTypes()
	vals := make(map[string]cty.Value)

	for name, attrType := range attrTypes {
		if val, ok := m[name]; ok {
			ctyVal, err := goToCtyValue(val, attrType)
			if err != nil {
				return cty.NilVal, fmt.Errorf("attribute %q (type: %s, value: %T): %w", name, attrType.FriendlyName(), val, err)
			}
			vals[name] = ctyVal
		} else {
			vals[name] = cty.NullVal(attrType)
		}
	}

	return cty.ObjectVal(vals), nil
}

func goToCtyValue(v any, targetType cty.Type) (cty.Value, error) {
	if v == nil {
		return cty.NullVal(targetType), nil
	}

	switch targetType {
	case cty.String:
		switch val := v.(type) {
		case string:
			return cty.StringVal(val), nil
		default:
			return cty.StringVal(fmt.Sprintf("%v", v)), nil
		}
	case cty.Number:
		switch val := v.(type) {
		case int:
			return cty.NumberIntVal(int64(val)), nil
		case int64:
			return cty.NumberIntVal(val), nil
		case float64:
			return cty.NumberFloatVal(val), nil
		default:
			return cty.NilVal, fmt.Errorf("cannot convert %T to number", v)
		}
	case cty.Bool:
		switch val := v.(type) {
		case bool:
			return cty.BoolVal(val), nil
		default:
			return cty.NilVal, fmt.Errorf("cannot convert %T to bool", v)
		}
	case cty.DynamicPseudoType:
		return goToCtyValueDynamic(v)
	}

	if targetType.IsObjectType() {
		if m, ok := v.(map[string]any); ok {
			return mapToCtyValue(m, targetType)
		}
		return cty.NilVal, fmt.Errorf("expected map[string]any for object type, got %T", v)
	}

	if targetType.IsListType() {
		return goToCtyList(v, targetType.ElementType())
	}

	if targetType.IsSetType() {
		return goToCtySet(v, targetType.ElementType())
	}

	if targetType.IsMapType() {
		return goToCtyMap(v, targetType.ElementType())
	}

	if targetType.IsTupleType() {
		return goToCtyTuple(v, targetType.TupleElementTypes())
	}

	return cty.NilVal, fmt.Errorf("unsupported target type: %s for value type %T", targetType.FriendlyName(), v)
}

func goToCtyValueDynamic(v any) (cty.Value, error) {
	if v == nil {
		return cty.NullVal(cty.DynamicPseudoType), nil
	}

	switch val := v.(type) {
	case string:
		return cty.StringVal(val), nil
	case bool:
		return cty.BoolVal(val), nil
	case int:
		return cty.NumberIntVal(int64(val)), nil
	case int64:
		return cty.NumberIntVal(val), nil
	case float64:
		return cty.NumberFloatVal(val), nil
	case []any:
		if len(val) == 0 {
			return cty.EmptyTupleVal, nil
		}
		vals := make([]cty.Value, len(val))
		for i, item := range val {
			ctyVal, err := goToCtyValueDynamic(item)
			if err != nil {
				return cty.NilVal, err
			}
			vals[i] = ctyVal
		}
		return cty.TupleVal(vals), nil
	case map[string]any:
		if len(val) == 0 {
			return cty.EmptyObjectVal, nil
		}
		vals := make(map[string]cty.Value)
		for k, item := range val {
			ctyVal, err := goToCtyValueDynamic(item)
			if err != nil {
				return cty.NilVal, err
			}
			vals[k] = ctyVal
		}
		return cty.ObjectVal(vals), nil
	default:
		return cty.NilVal, fmt.Errorf("unsupported type %T", v)
	}
}

func goToCtyList(v any, elemType cty.Type) (cty.Value, error) {
	slice, ok := v.([]any)
	if !ok {
		return cty.NullVal(cty.List(elemType)), nil
	}

	if len(slice) == 0 {
		return cty.ListValEmpty(elemType), nil
	}

	vals := make([]cty.Value, len(slice))
	for i, item := range slice {
		ctyVal, err := goToCtyValue(item, elemType)
		if err != nil {
			return cty.NilVal, err
		}
		vals[i] = ctyVal
	}
	return cty.ListVal(vals), nil
}

func goToCtySet(v any, elemType cty.Type) (cty.Value, error) {
	slice, ok := v.([]any)
	if !ok {
		return cty.NullVal(cty.Set(elemType)), nil
	}

	if len(slice) == 0 {
		return cty.SetValEmpty(elemType), nil
	}

	vals := make([]cty.Value, len(slice))
	for i, item := range slice {
		ctyVal, err := goToCtyValue(item, elemType)
		if err != nil {
			return cty.NilVal, err
		}
		vals[i] = ctyVal
	}
	return cty.SetVal(vals), nil
}

func goToCtyMap(v any, elemType cty.Type) (cty.Value, error) {
	var vals map[string]cty.Value

	switch m := v.(type) {
	case map[string]any:
		if len(m) == 0 {
			return cty.MapValEmpty(elemType), nil
		}
		vals = make(map[string]cty.Value)
		for k, item := range m {
			ctyVal, err := goToCtyValue(item, elemType)
			if err != nil {
				return cty.NilVal, fmt.Errorf("map key %q: %w", k, err)
			}
			vals[k] = ctyVal
		}
	case map[any]any:
		if len(m) == 0 {
			return cty.MapValEmpty(elemType), nil
		}
		vals = make(map[string]cty.Value)
		for k, item := range m {
			keyStr, ok := k.(string)
			if !ok {
				keyStr = fmt.Sprintf("%v", k)
			}
			ctyVal, err := goToCtyValue(item, elemType)
			if err != nil {
				return cty.NilVal, fmt.Errorf("map key %q: %w", keyStr, err)
			}
			vals[keyStr] = ctyVal
		}
	default:
		return cty.NilVal, fmt.Errorf("expected map[string]any or map[any]any for map type, got %T", v)
	}

	return cty.MapVal(vals), nil
}

func goToCtyTuple(v any, elemTypes []cty.Type) (cty.Value, error) {
	slice, ok := v.([]any)
	if !ok {
		return cty.NilVal, fmt.Errorf("expected []any for tuple type, got %T", v)
	}

	if len(slice) != len(elemTypes) {
		return cty.NilVal, fmt.Errorf("tuple expects %d elements, got %d", len(elemTypes), len(slice))
	}

	vals := make([]cty.Value, len(slice))
	for i, item := range slice {
		ctyVal, err := goToCtyValue(item, elemTypes[i])
		if err != nil {
			return cty.NilVal, fmt.Errorf("tuple element %d: %w", i, err)
		}
		vals[i] = ctyVal
	}
	return cty.TupleVal(vals), nil
}

func ctyValueToMap(val cty.Value) map[string]any {
	if val.IsNull() || !val.IsKnown() {
		return nil
	}

	if !val.Type().IsObjectType() && !val.Type().IsMapType() {
		return nil
	}

	result := make(map[string]any)
	for it := val.ElementIterator(); it.Next(); {
		key, v := it.Element()
		keyStr := key.AsString()
		result[keyStr] = ctyValueToGo(v)
	}
	return result
}

func ctyValueToGo(val cty.Value) any {
	if val.IsNull() || !val.IsKnown() {
		return nil
	}

	ty := val.Type()

	switch {
	case ty == cty.String:
		return val.AsString()
	case ty == cty.Number:
		bf := val.AsBigFloat()
		if bf.IsInt() {
			i, _ := bf.Int64()
			return i
		}
		f, _ := bf.Float64()
		return f
	case ty == cty.Bool:
		return val.True()
	case ty.IsListType(), ty.IsTupleType(), ty.IsSetType():
		var result []any
		for it := val.ElementIterator(); it.Next(); {
			_, v := it.Element()
			result = append(result, ctyValueToGo(v))
		}
		return result
	case ty.IsMapType(), ty.IsObjectType():
		result := make(map[string]any)
		for it := val.ElementIterator(); it.Next(); {
			k, v := it.Element()
			result[k.AsString()] = ctyValueToGo(v)
		}
		return result
	default:
		return nil
	}
}
