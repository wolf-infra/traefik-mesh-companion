//go:build contract

// Package contracttest checks that a provider's published OpenAPI spec still offers what Meshpost
// relies on: operations that exist and are not deprecated, and the fields Meshpost reads and writes.
// It needs no account, so the weekly contract workflow runs it for every provider with a spec.
package contracttest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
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
	root     map[string]any
	provider string // e.g. "Cloudflare", for notices
	url      string
}

// Load downloads and decodes a JSON or YAML OpenAPI spec published by provider.
func Load(t T, provider, url string) *Spec {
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
	s.provider, s.url = provider, url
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
	if deprecated(node) {
		n := s.deprecationNotice(name, node)
		t.Errorf("%s is deprecated: why: %s; replacement: %s; when: %s", name, n.why, n.replacement, n.when)
		s.writeNotice(t, n)
	}
	return &Op{spec: s, name: name, node: node}
}

// RequireServer fails the test unless the spec still lists baseURL as a server, so a move to a
// new API version (a v5) is noticed while the old one still works.
func (s *Spec) RequireServer(t T, baseURL string) {
	t.Helper()
	servers, _ := s.root["servers"].([]any)
	var have []string
	for _, srv := range servers {
		m, _ := srv.(map[string]any)
		u, _ := m["url"].(string)
		if strings.TrimRight(u, "/") == strings.TrimRight(baseURL, "/") {
			return
		}
		have = append(have, u)
	}
	t.Errorf("the spec no longer lists %s as a server (it lists %v)", baseURL, have)
	s.writeNotice(t, notice{
		title:       fmt.Sprintf("%s API base URL changed from %s", s.provider, baseURL),
		what:        fmt.Sprintf("The %s spec no longer lists `%s`, the base URL Meshpost calls. It lists: %s.", s.provider, baseURL, strings.Join(have, ", ")),
		why:         "Usually a new API version. The spec gives no reason.",
		replacement: fmt.Sprintf("Probably %s. Check the provider's changelog before moving Meshpost's client to it.", strings.Join(have, ", ")),
		when:        "Not stated in the spec. The old base URL may keep working for a while.",
	})
}

// notice is one change a provider announced in its spec, as the tracking issue will show it.
type notice struct {
	title, what, why, replacement, when, raw string
}

// deprecated reports whether an operation is marked deprecated, by the OpenAPI flag or by the
// availability extensions some providers (Cloudflare) set instead.
func deprecated(node map[string]any) bool {
	if dep, _ := node["deprecated"].(bool); dep {
		return true
	}
	for _, k := range []string{"x-fern-availability", "x-forge-availability"} {
		if v, _ := node[k].(string); v == "deprecated" {
			return true
		}
	}
	return false
}

// deprecationExtensions are the fields providers use to explain a deprecation.
var deprecationExtensions = []string{"x-cfDeprecation", "x-stainless-deprecation-message", "x-sunset", "x-forge-sunset", "x-fern-availability", "x-forge-availability", "deprecated"}

// replacementHint finds the sentence of a deprecation note that names what to use instead.
var replacementHint = regexp.MustCompile(`(?i)[^.]*\b(in favou?r of|replaced by|instead|migrate to|use the)\b[^.]*\.?`)

func (s *Spec) deprecationNotice(name string, node map[string]any) notice {
	var reasons, dates []string
	if d, ok := node["x-cfDeprecation"].(map[string]any); ok {
		if v, _ := d["description"].(string); v != "" {
			reasons = append(reasons, v)
		}
		if v, _ := d["eol"].(string); v != "" {
			dates = append(dates, "end of life "+v)
		}
	}
	if v, _ := node["x-stainless-deprecation-message"].(string); v != "" {
		reasons = append(reasons, v)
	}
	for _, k := range []string{"x-sunset", "x-forge-sunset"} {
		if v := fmt.Sprint(node[k]); node[k] != nil && !slices.Contains(dates, "sunset "+v) {
			dates = append(dates, "sunset "+v)
		}
	}
	summary, _ := node["summary"].(string)
	desc, _ := node["description"].(string)

	n := notice{
		title:       fmt.Sprintf("%s deprecates %s", s.provider, name),
		what:        fmt.Sprintf("`%s` (%s), an operation Meshpost calls, is marked deprecated in the %s spec.", name, summary, s.provider),
		why:         strings.Join(reasons, " "),
		replacement: replacementHint.FindString(strings.Join(append(reasons, desc), " ")),
		when:        strings.Join(dates, ", "),
	}
	if n.why == "" {
		n.why = "The spec gives no reason."
	}
	if n.replacement = strings.TrimSpace(n.replacement); n.replacement == "" {
		n.replacement = "Not named in the spec. Check the provider's changelog."
	}
	if n.when == "" {
		n.when = "No removal date in the spec yet."
	}
	raw := map[string]any{}
	for _, k := range deprecationExtensions {
		if v, ok := node[k]; ok {
			raw[k] = v
		}
	}
	b, _ := json.MarshalIndent(raw, "", "  ")
	n.raw = string(b)
	return n
}

// writeNotice saves a notice as Markdown in $CONTRACT_NOTICES (one file per notice, the first
// line is the issue title) for the workflow to open an issue from. Without it, nothing is written.
func (s *Spec) writeNotice(t T, n notice) {
	t.Helper()
	dir := os.Getenv("CONTRACT_NOTICES")
	if dir == "" {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", n.title)
	fmt.Fprintf(&b, "**What:** %s\n\n**Why:** %s\n\n**Replacement:** %s\n\n**When:** %s\n\n", n.what, n.why, n.replacement, n.when)
	fmt.Fprintf(&b, "**Source:** %s\n\n", s.url)
	if n.raw != "" && n.raw != "{}" {
		fmt.Fprintf(&b, "<details><summary>Spec fields</summary>\n\n```json\n%s\n```\n</details>\n\n", n.raw)
	}
	b.WriteString("Found by the weekly contract tests. Update Meshpost's client before the removal date, then close this issue.\n")
	slug := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(n.title), "-"), "-")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Errorf("writing notice: %v", err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, slug+".md"), []byte(b.String()), 0o644); err != nil {
		t.Errorf("writing notice: %v", err)
	}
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
