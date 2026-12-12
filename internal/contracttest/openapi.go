//go:build contract

// Package contracttest checks that a provider's published OpenAPI spec still offers what TMC
// relies on: operations that exist and are not deprecated, and the fields TMC reads and writes.
// It needs no account, so the weekly contract workflow runs it for every provider with a spec.
package contracttest

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// T is the part of testing.T the checks use; a recorder can stand in for it in self-tests.
type T interface {
	Helper()
	Errorf(format string, args ...any)
	Fatalf(format string, args ...any)
}

// Spec is a decoded OpenAPI document.
type Spec struct {
	root map[string]any
}

// Load downloads and decodes a JSON or YAML OpenAPI spec.
func Load(t T, url string) *Spec {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("downloading %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("downloading %s: HTTP %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading %s: %v", url, err)
	}
	s, err := Parse(data)
	if err != nil {
		t.Fatalf("decoding %s: %v", url, err)
	}
	return s
}

// Parse decodes a JSON or YAML OpenAPI document.
func Parse(data []byte) (*Spec, error) {
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		if yerr := yaml.Unmarshal(data, &root); yerr != nil {
			return nil, yerr
		}
	}
	return &Spec{root: root}, nil
}

// Op is one operation (path + method) of the spec.
type Op struct {
	spec *Spec
	name string
	node map[string]any
}

// Operation fails the test unless path+method exists and is not deprecated.
func (s *Spec) Operation(t T, method, path string) *Op {
	t.Helper()
	paths, _ := s.root["paths"].(map[string]any)
	item, _ := paths[path].(map[string]any)
	node, _ := item[strings.ToLower(method)].(map[string]any)
	name := method + " " + path
	if node == nil {
		t.Fatalf("%s is no longer in the spec", name)
	}
	if dep, _ := node["deprecated"].(bool); dep {
		t.Errorf("%s is deprecated", name)
	}
	return &Op{spec: s, name: name, node: node}
}

// RequireParams fails the test unless the operation (or its path) declares these parameters.
func (o *Op) RequireParams(t T, names ...string) {
	t.Helper()
	have := map[string]bool{}
	params, _ := o.node["parameters"].([]any)
	for _, p := range params {
		if m, ok := o.spec.deref(p).(map[string]any); ok {
			n, _ := m["name"].(string)
			have[n] = true
		}
	}
	for _, n := range names {
		if !have[n] {
			t.Errorf("%s: parameter %q is gone (have %v)", o.name, n, keys(have))
		}
	}
}

// RequireRequestFields fails unless the JSON request body can carry these fields.
func (o *Op) RequireRequestFields(t T, fields ...string) {
	t.Helper()
	body, _ := o.spec.deref(o.node["requestBody"]).(map[string]any)
	require(t, o.name+" request", o.spec.fields(jsonSchema(body)), fields)
}

// RequireResponseFields fails unless the JSON response for status can contain these fields.
func (o *Op) RequireResponseFields(t T, status string, fields ...string) {
	t.Helper()
	responses, _ := o.node["responses"].(map[string]any)
	resp, _ := o.spec.deref(responses[status]).(map[string]any)
	if resp == nil {
		t.Fatalf("%s: no %s response in the spec", o.name, status)
	}
	require(t, o.name+" response", o.spec.fields(jsonSchema(resp)), fields)
}

func jsonSchema(node map[string]any) any {
	content, _ := node["content"].(map[string]any)
	for mediaType, v := range content {
		if strings.Contains(mediaType, "json") {
			m, _ := v.(map[string]any)
			return m["schema"]
		}
	}
	return nil
}

// fields collects every property name reachable from a schema: through $ref, allOf/oneOf/anyOf,
// nested objects and array items. Field names can then be checked without modelling the
// provider's whole envelope (Cloudflare wraps lists in {"result": [...]}, NetBird does not).
func (s *Spec) fields(schema any) map[string]bool {
	out := map[string]bool{}
	seen := map[string]bool{}
	var walk func(node any, depth int)
	walk = func(node any, depth int) {
		m, ok := node.(map[string]any)
		if !ok || depth > 25 {
			return
		}
		if ref, ok := m["$ref"].(string); ok {
			if seen[ref] {
				return
			}
			seen[ref] = true
			walk(s.resolve(ref), depth+1)
			return
		}
		if props, ok := m["properties"].(map[string]any); ok {
			for name, sub := range props {
				out[name] = true
				walk(sub, depth+1)
			}
		}
		for _, k := range []string{"allOf", "oneOf", "anyOf"} {
			list, _ := m[k].([]any)
			for _, sub := range list {
				walk(sub, depth+1)
			}
		}
		walk(m["items"], depth+1)
		walk(m["additionalProperties"], depth+1)
	}
	walk(schema, 0)
	return out
}

func (s *Spec) deref(node any) any {
	if m, ok := node.(map[string]any); ok {
		if ref, ok := m["$ref"].(string); ok {
			return s.deref(s.resolve(ref))
		}
	}
	return node
}

// resolve follows a local JSON pointer such as "#/components/schemas/Record".
func (s *Spec) resolve(ref string) any {
	var node any = s.root
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		m, ok := node.(map[string]any)
		if !ok {
			return nil
		}
		node = m[part]
	}
	return node
}

func require(t T, what string, have map[string]bool, want []string) {
	t.Helper()
	for _, f := range want {
		if !have[f] {
			t.Errorf("%s: field %q is gone", what, f)
		}
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return slices.Clip(out)
}
