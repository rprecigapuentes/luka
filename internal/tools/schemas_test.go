package tools_test

import (
	"encoding/json"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/rprecigapuentes/luka/internal/tools"
)

// R24.5b: every tool declares an input schema and an outputSchema, and both
// are well-formed JSON Schemas whose root is an object (MCP requires an object
// root for structured content).
func TestSchemasAllTools(t *testing.T) {
	for _, allowWrite := range []bool{true, false} {
		r := tools.New(newService(t), allowWrite)
		if len(r.List()) == 0 {
			t.Fatal("registry is empty")
		}
		for _, tool := range r.List() {
			for kind, raw := range map[string]json.RawMessage{"input": tool.Input, "output": tool.Output} {
				if len(raw) == 0 {
					t.Errorf("%s: no %s schema", tool.Name, kind)
					continue
				}
				var s jsonschema.Schema
				if err := json.Unmarshal(raw, &s); err != nil {
					t.Errorf("%s: %s schema is not a JSON Schema: %v", tool.Name, kind, err)
					continue
				}
				if _, err := s.Resolve(nil); err != nil {
					t.Errorf("%s: %s schema does not resolve: %v", tool.Name, kind, err)
				}
				if s.Type != "object" {
					t.Errorf("%s: %s schema type = %q, want object", tool.Name, kind, s.Type)
				}
				if len(s.Properties) == 0 && kind == "output" {
					t.Errorf("%s: output schema describes no properties", tool.Name)
				}
			}
		}
	}
}
