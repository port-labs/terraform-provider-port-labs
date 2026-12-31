// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

type pageIdentifierStringValidator struct{}

func pageIdentifierValidator() validator.String { return pageIdentifierStringValidator{} }

func (pageIdentifierStringValidator) Description(context.Context) string {
	return "must be a valid Port page identifier"
}

func (v pageIdentifierStringValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (pageIdentifierStringValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !pageValidIdentifier(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid page identifier", "The page identifier must be nonempty, cannot be . or .., and must contain only allowed ASCII characters and complete Port system tokens.")
	}
}

// The API's token boundary is the ASCII word boundary after each $ token.
func pageValidIdentifier(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	tokens := []string{"$team", "$users", "$user", "$AuditLog", "$run", "$RunsHistory", "$home"}
	for i := 0; i < len(s); {
		c := s[i]
		if c == '$' {
			matched := false
			for _, token := range tokens {
				if strings.HasPrefix(s[i:], token) {
					end := i + len(token)
					if end == len(s) || !pageASCIIWord(s[end]) {
						i, matched = end, true
						break
					}
				}
			}
			if !matched {
				return false
			}
			continue
		}
		if !pageASCIIWord(c) && !strings.ContainsRune("@.:/\\=-", rune(c)) {
			return false
		}
		i++
	}
	return true
}

func pageASCIIWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

type pageJSONStringValidator struct{ kind string }

// The list-valued attributes attach this validator to each JSON element.
func pageJSONValidator(kind string) validator.String { return pageJSONStringValidator{kind: kind} }

func (v pageJSONStringValidator) Description(context.Context) string {
	return "must match the pinned Port page " + v.kind + " schema"
}

func (v pageJSONStringValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v pageJSONStringValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	schemas, err := pageSchemas()
	if err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid page validator", err.Error())
		return
	}
	schema, ok := schemas.Roots[v.kind]
	if !ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid page validator", fmt.Sprintf("Unknown page JSON validator kind %q.", v.kind))
		return
	}
	decoder := json.NewDecoder(strings.NewReader(req.ConfigValue.ValueString()))
	decoder.UseNumber()
	value, err := pageDecodeJSON(decoder, 0)
	if err == nil {
		_, err = decoder.Token()
		if errors.Is(err, io.EOF) {
			err = nil
		} else if err == nil {
			err = fmt.Errorf("unexpected trailing JSON value")
		}
	}
	if err == nil && value == nil {
		err = fmt.Errorf("must be a JSON object; omit the attribute instead of using JSON null")
	}
	if err == nil && pageFilterRefused(v.kind, value) {
		resp.Diagnostics.AddAttributeError(req.Path, "Page filters are not supported", pageFilterNote)
		return
	}
	if err == nil {
		// Widgets and filters are lists of JSON strings in the Terraform surface.
		if v.kind != "page_date_filter" {
			schema = schema.Items
		}
		err = pageValidateSchema(schemas, schema, value, "$", 0)
	}
	if err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid page JSON", err.Error())
	}
}

// Decode explicitly to reject duplicate object keys rather than silently
// accepting the last occurrence, which can hide an invalid configuration.
func pageDecodeJSON(d *json.Decoder, depth int) (any, error) {
	if depth > 256 {
		return nil, fmt.Errorf("JSON nesting exceeds 256 levels")
	}
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	delim, composite := token.(json.Delim)
	if !composite {
		return token, nil
	}
	switch delim {
	case '{':
		obj := map[string]any{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			name, ok := key.(string)
			if !ok {
				return nil, fmt.Errorf("expected an object key")
			}
			if _, exists := obj[name]; exists {
				return nil, fmt.Errorf("duplicate object key %q", name)
			}
			obj[name], err = pageDecodeJSON(d, depth+1)
			if err != nil {
				return nil, err
			}
		}
		_, err = d.Token()
		return obj, err
	case '[':
		var array []any
		array = make([]any, 0)
		for d.More() {
			item, err := pageDecodeJSON(d, depth+1)
			if err != nil {
				return nil, err
			}
			array = append(array, item)
		}
		_, err = d.Token()
		return array, err
	default:
		return nil, fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}

type pageSchema struct {
	Ref                  string                 `json:"$ref"`
	Type                 string                 `json:"type"`
	Properties           map[string]*pageSchema `json:"properties"`
	Required             []string               `json:"required"`
	AdditionalProperties *pageAdditionalSchema  `json:"additionalProperties"`
	Items                *pageSchema            `json:"items"`
	PropertyNames        *pageSchema            `json:"propertyNames"`
	Enum                 []any                  `json:"enum"`
	AnyOf                []*pageSchema          `json:"anyOf"`
	OneOf                []*pageSchema          `json:"oneOf"`
	AllOf                []*pageSchema          `json:"allOf"`
	Pattern              string                 `json:"pattern"`
	Format               string                 `json:"format"`
	Minimum              *json.Number           `json:"minimum"`
	Maximum              *json.Number           `json:"maximum"`
	MinLength            *int                   `json:"minLength"`
	MaxLength            *int                   `json:"maxLength"`
	MinItems             *int                   `json:"minItems"`
}

type pageAdditionalSchema struct {
	Allowed bool
	Schema  *pageSchema
}

func (a *pageAdditionalSchema) UnmarshalJSON(data []byte) error {
	if string(data) == "true" || string(data) == "false" {
		return json.Unmarshal(data, &a.Allowed)
	}
	a.Allowed = true
	a.Schema = &pageSchema{}
	return json.Unmarshal(data, a.Schema)
}

type pageSchemaSet struct {
	Roots map[string]*pageSchema `json:"roots"`
	Refs  map[string]*pageSchema `json:"refs"`
}

var pageSchemaOnce sync.Once
var pageSchemaCache pageSchemaSet
var pageSchemaError error

func pageSchemas() (*pageSchemaSet, error) {
	pageSchemaOnce.Do(func() {
		pageSchemaError = json.Unmarshal([]byte(pageValidationSchema), &pageSchemaCache)
	})
	return &pageSchemaCache, pageSchemaError
}

func pageValidateSchema(set *pageSchemaSet, schema *pageSchema, value any, path string, depth int) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%s: %s", path, fmt.Sprintf(format, args...))
	}
	if schema == nil || depth > 512 {
		return fail("invalid schema or nesting too deep")
	}
	if schema.Ref != "" {
		const prefix = "#/components/schemas/"
		ref := set.Refs[strings.TrimPrefix(schema.Ref, prefix)]
		if !strings.HasPrefix(schema.Ref, prefix) || ref == nil {
			return fail("unresolved schema reference %q", schema.Ref)
		}
		// Reject the deprecated widget even inside a grouper's nested widgets.
		if schema.Ref == prefix+"docs_f24f6518fd673994___schema0" {
			if obj, ok := value.(map[string]any); ok && obj["type"] == "line-chart" {
				return fail("line-chart is deprecated; use multi-line-chart")
			}
		}
		if err := pageValidateSchema(set, ref, value, path, depth+1); err != nil {
			return err
		}
		if schema.Ref == prefix+"docs_f24f6518fd673994___schema0" {
			if obj, ok := value.(map[string]any); ok && obj["type"] == "dashboard-widget" {
				if err := pageValidateDashboardLayout(obj); err != nil {
					return fail("%s", err)
				}
			}
		}
	}
	for _, s := range schema.AllOf {
		if err := pageValidateSchema(set, s, value, path, depth+1); err != nil {
			return err
		}
	}
	for _, union := range []struct {
		name string
		list []*pageSchema
	}{{"anyOf", schema.AnyOf}, {"oneOf", schema.OneOf}} {
		if len(union.list) == 0 {
			continue
		}
		matches := 0
		var relevant error
		for _, s := range union.list {
			err := pageValidateSchema(set, s, value, path, depth+1)
			if err == nil {
				matches++
			} else if obj, ok := value.(map[string]any); ok && pageSchemaMatchesType(s, obj) {
				relevant = err
			}
		}
		if matches == 0 || union.name == "oneOf" && matches != 1 {
			if relevant != nil && matches == 0 {
				return relevant
			}
			return fail("does not match %s (%d matching variants)", union.name, matches)
		}
	}
	if len(schema.Enum) > 0 {
		found := false
		for _, allowed := range schema.Enum {
			if pageEnumEqual(value, allowed) {
				found = true
				break
			}
		}
		if !found {
			return fail("must be one of %v", schema.Enum)
		}
	}
	switch schema.Type {
	case "":
	case "null":
		if value != nil {
			return fail("must be null")
		}
	case "object":
		obj, ok := value.(map[string]any)
		if !ok {
			return fail("must be an object")
		}
		for _, name := range schema.Required {
			if _, ok := obj[name]; !ok {
				return fail("missing required property %q", name)
			}
		}
		for name, child := range obj {
			childPath := path + "[" + strconv.Quote(name) + "]"
			if schema.PropertyNames != nil {
				if err := pageValidateSchema(set, schema.PropertyNames, name, childPath, depth+1); err != nil {
					return err
				}
			}
			if property, ok := schema.Properties[name]; ok {
				if err := pageValidateSchema(set, property, child, childPath, depth+1); err != nil {
					return err
				}
			} else if schema.AdditionalProperties != nil {
				if !schema.AdditionalProperties.Allowed {
					return fail("unknown property %q", name)
				}
				if schema.AdditionalProperties.Schema != nil {
					if err := pageValidateSchema(set, schema.AdditionalProperties.Schema, child, childPath, depth+1); err != nil {
						return err
					}
				}
			}
		}
	case "array":
		array, ok := value.([]any)
		if !ok {
			return fail("must be an array")
		}
		if schema.MinItems != nil && len(array) < *schema.MinItems {
			return fail("must contain at least %d items", *schema.MinItems)
		}
		if schema.Items != nil {
			for i, child := range array {
				if err := pageValidateSchema(set, schema.Items, child, fmt.Sprintf("%s[%d]", path, i), depth+1); err != nil {
					return err
				}
			}
		}
	case "string":
		s, ok := value.(string)
		if !ok {
			return fail("must be a string")
		}
		length := utf8.RuneCountInString(s)
		if schema.MinLength != nil && length < *schema.MinLength || schema.MaxLength != nil && length > *schema.MaxLength {
			return fail("string length is outside the permitted range")
		}
		if schema.Pattern != "" {
			match, err := pageMatchPattern(schema.Pattern, s)
			if err != nil {
				return fail("unsupported schema pattern: %v", err)
			}
			if !match {
				return fail("does not match the required pattern")
			}
		}
		if schema.Format == "uri" {
			u, err := url.Parse(s)
			if err != nil || !u.IsAbs() {
				return fail("must be an absolute URI")
			}
		}
	case "integer", "number":
		n, ok := value.(json.Number)
		if !ok {
			return fail("must be a %s", schema.Type)
		}
		number, ok := new(big.Rat).SetString(string(n))
		if !ok || schema.Type == "integer" && !number.IsInt() {
			return fail("must be a %s", schema.Type)
		}
		for _, bound := range []struct {
			value *json.Number
			min   bool
		}{{schema.Minimum, true}, {schema.Maximum, false}} {
			if bound.value != nil {
				limit, ok := new(big.Rat).SetString(string(*bound.value))
				if !ok || bound.min && number.Cmp(limit) < 0 || !bound.min && number.Cmp(limit) > 0 {
					return fail("number is outside the permitted range")
				}
			}
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fail("must be a boolean")
		}
	default:
		return fail("unsupported schema type %q", schema.Type)
	}
	return nil
}

// These cross-field constraints are documented in the pinned widget schema,
// but are not encoded as JSON Schema constraints.
func pageValidateDashboardLayout(widget map[string]any) error {
	children := widget["widgets"].([]any)
	rows := widget["layout"].([]any)
	widgetIDs := make(map[string]bool, len(children))
	for _, child := range children {
		id, ok := child.(map[string]any)["id"].(string)
		if !ok || widgetIDs[id] {
			return fmt.Errorf("dashboard child widgets must have unique IDs referenced by the layout")
		}
		widgetIDs[id] = true
	}

	used := make(map[string]bool, len(children))
	count := 0
	for _, rawRow := range rows {
		row := rawRow.(map[string]any)
		height, ok := new(big.Rat).SetString(string(row["height"].(json.Number)))
		if !ok || height.Cmp(big.NewRat(400, 1)) < 0 {
			return fmt.Errorf("dashboard row height must be at least 400")
		}
		columns := row["columns"].([]any)
		if len(columns) > 4 {
			return fmt.Errorf("dashboard rows may contain at most four columns")
		}
		total := int64(0)
		for _, rawColumn := range columns {
			column := rawColumn.(map[string]any)
			size, ok := new(big.Rat).SetString(string(column["size"].(json.Number)))
			if !ok || !size.IsInt() || !size.Num().IsInt64() || size.Cmp(big.NewRat(3, 1)) < 0 || size.Cmp(big.NewRat(12, 1)) > 0 {
				return fmt.Errorf("dashboard column sizes must be whole numbers between 3 and 12")
			}
			total += size.Num().Int64()
			id := column["id"].(string)
			if !widgetIDs[id] || used[id] {
				return fmt.Errorf("dashboard column IDs must reference distinct child widget IDs")
			}
			used[id] = true
			count++
		}
		if total != 12 {
			return fmt.Errorf("dashboard column sizes in each row must sum to 12")
		}
	}
	if count != len(children) {
		return fmt.Errorf("dashboard layout must reference each child widget exactly once")
	}
	return nil
}

func pageEnumEqual(value, allowed any) bool {
	if n, ok := value.(json.Number); ok {
		if number, ok := allowed.(float64); ok {
			a, aok := new(big.Rat).SetString(string(n))
			b, bok := new(big.Rat).SetString(strconv.FormatFloat(number, 'g', -1, 64))
			return aok && bok && a.Cmp(b) == 0
		}
		return false
	}
	switch v := value.(type) {
	case string:
		s, ok := allowed.(string)
		return ok && v == s
	case bool:
		b, ok := allowed.(bool)
		return ok && v == b
	case nil:
		return allowed == nil
	default:
		return false
	}
}

func pageSchemaMatchesType(schema *pageSchema, obj map[string]any) bool {
	typeSchema := schema.Properties["type"]
	if typeSchema == nil {
		return false
	}
	for _, allowed := range typeSchema.Enum {
		if obj["type"] == allowed {
			return true
		}
	}
	return false
}

func pageMatchPattern(pattern, value string) (bool, error) {
	// Go regexp lacks lookahead. These are the only two lookaheads in the
	// pinned page schemas; preserve their meaning before compiling the rest.
	if strings.HasPrefix(pattern, `^(?!\.{1,2}$)`) {
		if value == "." || value == ".." {
			return false, nil
		}
		pattern = strings.Replace(pattern, `^(?!\.{1,2}$)`, "^", 1)
	}
	if pattern == `^\/(?!\/)` {
		return strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//"), nil
	}
	return regexp.MatchString(pattern, value)
}

// pageFilterRefused reports the E4 exclusion: a page filter object, or a preset
// that contains a query-bearing filter, cannot satisfy the pinned schema.
func pageFilterRefused(kind string, value any) bool {
	object, ok := value.(map[string]any)
	if !ok {
		return false
	}
	switch kind {
	case "page_filters":
		return true
	case "page_filter_presets":
		filters, _ := object["filters"].([]any)
		for _, filter := range filters {
			if entry, ok := filter.(map[string]any); ok {
				if _, hasQuery := entry["query"]; hasQuery {
					return true
				}
			}
		}
	}
	return false
}
