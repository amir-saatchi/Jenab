package store

import "encoding/json"

// StepOpSchema is the JSON Schema of a step's op: opNames.
const StepOpSchema = `{"type": "string", "enum": ["create_table", "add_column", "rename_table", "rename_column", "create_index", "drop_index", "annotate_column", "insert_rows", "copy_data", "rebuild_table", "widen_table", "drop_column", "drop_table", "set_match_on"]}`

// StepSchema is the JSON Schema of one migration step, as the schema agent
// sees it (SPEC 8.2): every field parseSteps takes, and nothing else, which
// TestStepSchemaMatchesParser checks. Some APIs keep only the declared
// fields of a tool call, so none may be left to the description or a skill.
//
// It is one flat object rather than a oneOf per op, since not every API
// takes that. Three fields have another shape for some ops; each is an anyOf
// without a type or description beside it, which Gemini would read instead.
// For the same reason there are no type arrays and no $ref, and kind's ""
// isn't an enum value.
//
// The model sees it, nothing checks a call against it: parseSteps is the
// judge, takes more (a type in lower case, null for a field left out) and
// reports by path.
var StepSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"op": ` + StepOpSchema + `,
		"table": {"type": "string", "description": "The table to work on."},
		"columns": {
			"type": "array",
			"description": "create_table, rebuild_table: column objects. create_index, copy_data: column names.",
			"items": {"anyOf": [` + columnSchema("") + `, {"type": "string"}]}
		},
		"column": {"anyOf": [` + columnSchema("add_column, widen_table: the new column.") + `, {"type": "string", "description": "annotate_column, drop_column: the column's name."}]},
		"primary_key": {"type": "array", "items": {"type": "string"}, "description": "create_table, rebuild_table: the key's columns; required."},
		"unique": {"anyOf": [
			{"type": "array", "items": {"type": "array", "items": {"type": "string"}}, "description": "create_table, rebuild_table: a list of column lists."},
			{"type": "boolean", "description": "create_index: a unique index."}
		]},
		"foreign_keys": {
			"type": "array",
			"description": "create_table, rebuild_table.",
			"items": {
				"type": "object",
				"properties": {
					"columns": {"type": "array", "items": {"type": "string"}},
					"table": {"type": "string", "description": "The other table."},
					"to": {"type": "array", "items": {"type": "string"}, "description": "Its columns; its primary key by default."},
					"on_delete": ` + fkActionSchema + `,
					"on_update": ` + fkActionSchema + `
				},
				"required": ["columns", "table"]
			}
		},
		"match_on": {"type": "array", "items": {"type": "string"}, "description": "create_table, set_match_on: the match columns; [] removes them."},
		"value": {"type": "string", "description": "add_column, widen_table: the old rows' value, as SQL."},
		"from": {"type": "string", "description": "rename_table, rename_column: the old name. copy_data: one SELECT."},
		"to": {"type": "string", "description": "rename_table, rename_column: the new name. widen_table: a new table name, optional."},
		"name": {"type": "string", "description": "create_index (optional), drop_index: the index."},
		"kind": {"type": "string", "description": "annotate_column: object_ref, or \"\" to remove it."},
		"rows": {"type": "array", "items": {"type": "object"}, "description": "insert_rows: objects of column names and values, at most 50."},
		"into": {"type": "string", "description": "copy_data: the table to fill."},
		"mapping": {"type": "object", "description": "rebuild_table: new column names and their SQL expressions on the old row."}
	},
	"required": ["op"]
}`)

const fkActionSchema = `{"type": "string", "enum": ["cascade", "set null", "set default", "restrict", "no action"]}`

// columnSchema is a column's definition (columnDef), with a description if
// there is one.
func columnSchema(desc string) string {
	if desc != "" {
		desc = `"description": "` + desc + `", `
	}
	return `{"type": "object", ` + desc + `"properties": {
		"name": {"type": "string"},
		"type": {"type": "string", "enum": ["TEXT", "INTEGER", "REAL", "BLOB"]},
		"not_null": {"type": "boolean"},
		"default": {"anyOf": [{"type": "string"}, {"type": "number"}, {"type": "boolean"}]},
		"check": {"type": "string", "description": "An SQL condition."}
	}, "required": ["name", "type"]}`
}
