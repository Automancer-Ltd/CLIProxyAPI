package helps

import (
	"bytes"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
)

// IsDevinGeminiModel reports whether a requested Devin model belongs to the
// Gemini family. Devin's Gemini backend rejects a tool parameter schema whose
// "type" is an array (live probe, 24 Dec 2026: ["number","null"] and
// ["string","number"] both answer 400 invalid_argument, while a single string
// type with nullable:true and anyOf with a null branch are accepted), so only
// these models get their tool schemas rewritten; every other Devin model is
// sent the schema the client declared.
func IsDevinGeminiModel(model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	name = strings.TrimPrefix(name, "devin/")
	base := thinking.ParseSuffix(name).ModelName
	if idx := strings.LastIndex(base, ":"); idx >= 0 {
		base = base[:idx]
	}
	base = strings.ReplaceAll(strings.TrimSpace(base), ".", "-")
	return strings.Contains(base, "gemini")
}

// NormalizeDevinGeminiToolParameters rewrites array "type" keywords in one tool
// parameter schema for Devin's Gemini backend. A type array with one non-null
// type becomes that type plus nullable:true (when "null" was among the types);
// several non-null types become anyOf branches. Sibling keywords (description,
// enum, constraints, ...) stay on the schema, or on each anyOf branch. A
// property literally named "type" is a property, not a keyword: only the
// "type" key of a schema object itself is rewritten, and the subschema under a
// property named "type" is still visited as a schema. Non-schema values (enum,
// const, default, examples, ...) are data and are never rewritten. When nothing
// changes the input bytes are returned untouched.
func NormalizeDevinGeminiToolParameters(params []byte) []byte {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return params
	}
	root := ojson.ParseBytes(params)
	if !root.IsObject() {
		return params
	}
	normalized, changed := normalizeDevinGeminiSchema(root, 0)
	if !changed {
		return params
	}
	return []byte(normalized)
}

const devinGeminiSchemaMaxDepth = 256

// normalizeDevinGeminiSchema returns the rewritten raw JSON for one schema
// object. It only inspects schema positions: keys of a schema object are
// keywords, the members of a "properties" (or $defs/definitions/...) map are
// property names whose values are schemas, and every other keyword's value is
// data unless it is a known applicator holding subschemas.
func normalizeDevinGeminiSchema(schema ojson.Result, depth int) (string, bool) {
	if !schema.IsObject() || depth > devinGeminiSchemaMaxDepth {
		return schema.Raw, false
	}
	typeMembers := schema.Get("type")
	types, hasArrayType := devinArrayStringTypes(typeMembers)

	// Rewrite every subschema first, keeping member order, so rewritten
	// keywords and subschemas are in place before the type rewrite below.
	var members []devinSchemaMember
	changed := false
	schema.ForEach(func(key, value ojson.Result) bool {
		name := key.String()
		next := value.Raw
		switch name {
		case "type":
			// Handled after the loop.
		case "properties", "$defs", "definitions", "patternProperties", "dependentSchemas":
			if value.IsObject() {
				var b strings.Builder
				b.WriteByte('{')
				first := true
				value.ForEach(func(propName, subschema ojson.Result) bool {
					rewritten, subChanged := normalizeDevinGeminiSchema(subschema, depth+1)
					if subChanged {
						changed = true
					}
					if !first {
						b.WriteByte(',')
					}
					first = false
					b.Write(ojson.AppendJSONString(nil, propName.String()))
					b.WriteByte(':')
					b.WriteString(rewritten)
					return true
				})
				b.WriteByte('}')
				next = b.String()
			}
		case "dependencies":
			// A map of subschemas or of property-name arrays; only object
			// values are schemas, arrays are data.
			if value.IsObject() {
				var b strings.Builder
				b.WriteByte('{')
				first := true
				value.ForEach(func(propName, subschema ojson.Result) bool {
					if subschema.IsObject() {
						rewritten, subChanged := normalizeDevinGeminiSchema(subschema, depth+1)
						if subChanged {
							changed = true
						}
						if !first {
							b.WriteByte(',')
						}
						first = false
						b.Write(ojson.AppendJSONString(nil, propName.String()))
						b.WriteByte(':')
						b.WriteString(rewritten)
					}
					return true
				})
				b.WriteByte('}')
				next = b.String()
			}
		case "additionalProperties", "unevaluatedProperties", "additionalItems", "unevaluatedItems",
			"contains", "propertyNames", "not", "if", "then", "else", "contentSchema":
			rewritten, subChanged := normalizeDevinGeminiSchema(value, depth+1)
			if subChanged {
				changed = true
			}
			next = rewritten
		case "items", "prefixItems":
			if value.IsArray() {
				var b strings.Builder
				b.WriteByte('[')
				for i, item := range value.Array() {
					rewritten, subChanged := normalizeDevinGeminiSchema(item, depth+1)
					if subChanged {
						changed = true
					}
					if i > 0 {
						b.WriteByte(',')
					}
					b.WriteString(rewritten)
				}
				b.WriteByte(']')
				next = b.String()
			} else {
				rewritten, subChanged := normalizeDevinGeminiSchema(value, depth+1)
				if subChanged {
					changed = true
				}
				next = rewritten
			}
		case "allOf", "anyOf", "oneOf":
			if value.IsArray() {
				var b strings.Builder
				b.WriteByte('[')
				for i, item := range value.Array() {
					rewritten, subChanged := normalizeDevinGeminiSchema(item, depth+1)
					if subChanged {
						changed = true
					}
					if i > 0 {
						b.WriteByte(',')
					}
					b.WriteString(rewritten)
				}
				b.WriteByte(']')
				next = b.String()
			}
		}
		members = append(members, devinSchemaMember{key: name, raw: next})
		return true
	})

	if !hasArrayType {
		if !changed {
			return schema.Raw, false
		}
		return devinSchemaObjectRaw(members), true
	}

	nullable := false
	var nonNull []string
	for _, t := range types {
		if t == "null" {
			nullable = true
		} else {
			nonNull = append(nonNull, t)
		}
	}
	if len(nonNull) == 0 {
		// Every member was "null" (or the array held no strings): there is no
		// single type to name, so leave the schema exactly as declared.
		if !changed {
			return schema.Raw, false
		}
		return devinSchemaObjectRaw(members), true
	}
	changed = true

	hasNullable := schema.Get("nullable").Exists()
	siblings := make([]devinSchemaMember, 0, len(members))
	for _, m := range members {
		if m.key == "type" {
			continue
		}
		siblings = append(siblings, m)
	}

	if len(nonNull) == 1 {
		out := make([]devinSchemaMember, 0, len(siblings)+2)
		out = append(out, devinSchemaMember{key: "type", raw: string(ojson.AppendJSONString(nil, nonNull[0]))})
		if nullable && !hasNullable {
			out = append(out, devinSchemaMember{key: "nullable", raw: "true"})
		}
		out = append(out, siblings...)
		return devinSchemaObjectRaw(out), true
	}

	branchSiblings := make([]devinSchemaMember, 0, len(siblings))
	for _, m := range siblings {
		if m.key != "anyOf" {
			branchSiblings = append(branchSiblings, m)
		}
	}
	branchMembers := func(t string) string {
		branch := make([]devinSchemaMember, 0, len(branchSiblings)+1)
		branch = append(branch, devinSchemaMember{key: "type", raw: string(ojson.AppendJSONString(nil, t))})
		branch = append(branch, branchSiblings...)
		return devinSchemaObjectRaw(branch)
	}
	var branches strings.Builder
	branches.WriteByte('[')
	for i, t := range nonNull {
		if i > 0 {
			branches.WriteByte(',')
		}
		branches.WriteString(branchMembers(t))
	}
	if nullable {
		branches.WriteByte(',')
		var nullBranch strings.Builder
		nullBranch.WriteString(`{"type":"null"`)
		for _, m := range branchSiblings {
			nullBranch.WriteByte(',')
			nullBranch.WriteString(string(ojson.AppendJSONString(nil, m.key)))
			nullBranch.WriteByte(':')
			nullBranch.WriteString(m.raw)
		}
		nullBranch.WriteByte('}')
		branches.WriteString(nullBranch.String())
	}
	branches.WriteByte(']')

	merged := false
	final := make([]devinSchemaMember, 0, len(siblings)+1)
	for _, m := range siblings {
		if m.key == "anyOf" {
			if !merged {
				final = append(final, devinSchemaMember{key: "anyOf", raw: devinMergeAnyOfRaw(branches.String(), m.raw)})
				merged = true
			}
			continue
		}
		final = append(final, m)
	}
	if !merged {
		final = append(final, devinSchemaMember{key: "anyOf", raw: branches.String()})
	}
	return devinSchemaObjectRaw(final), true
}

type devinSchemaMember struct {
	key string
	raw string
}

func devinSchemaObjectRaw(members []devinSchemaMember) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, m := range members {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(ojson.AppendJSONString(nil, m.key))
		b.WriteByte(':')
		b.WriteString(m.raw)
	}
	b.WriteByte('}')
	return b.String()
}

func devinArrayStringTypes(v ojson.Result) ([]string, bool) {
	if !v.IsArray() {
		return nil, false
	}
	var types []string
	for _, item := range v.Array() {
		if item.Type != ojson.String {
			return nil, false
		}
		types = append(types, item.Str)
	}
	if len(types) == 0 {
		return nil, false
	}
	return types, true
}

// devinMergeAnyOfRaw splices the branches of extra into the existing anyOf
// array raw, preserving both lists' order.
func devinMergeAnyOfRaw(extra, existing string) string {
	extra = strings.TrimSpace(extra)
	existing = strings.TrimSpace(existing)
	if !strings.HasPrefix(extra, "[") || !strings.HasSuffix(extra, "]") ||
		!strings.HasPrefix(existing, "[") || !strings.HasSuffix(existing, "]") {
		return extra
	}
	extraInner := strings.TrimSpace(extra[1 : len(extra)-1])
	existingInner := strings.TrimSpace(existing[1 : len(existing)-1])
	switch {
	case extraInner == "":
		return existing
	case existingInner == "":
		return extra
	default:
		return "[" + extraInner + "," + existingInner + "]"
	}
}
