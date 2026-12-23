//go:build contract

package contracttest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = `
openapi: 3.0.0
servers:
  - url: https://api.example.com/v4
paths:
  /old:
    get:
      summary: List old things
      description: Lists old things.
      x-fern-availability: deprecated
      x-sunset: "2027-06-30"
      x-cfDeprecation:
        description: This endpoint is deprecated in favor of GET /things/{id}.
        eol: "2027-06-30"
      responses:
        "200": {description: ok}
  /things/{id}:
    parameters:
      - $ref: '#/components/parameters/ID'
    get:
      parameters:
        - name: page
          in: query
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                properties:
                  result:
                    type: array
                    items:
                      $ref: '#/components/schemas/Thing'
    delete:
      deprecated: true
      responses:
        "200":
          description: ok
    post:
      requestBody:
        content:
          application/json:
            schema:
              oneOf:
                - $ref: '#/components/schemas/Thing'
                - allOf:
                    - $ref: '#/components/schemas/Thing'
                    - properties:
                        extra: {type: string}
      responses:
        "200": {description: ok}
components:
  parameters:
    ID: {name: id, in: path}
  schemas:
    Thing:
      type: object
      properties:
        id: {type: string}
        name: {type: string}
        self: {$ref: '#/components/schemas/Thing'}
`

func TestHelpers(t *testing.T) {
	s, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	get := s.Operation(t, "GET", "/things/{id}")
	get.RequireParams(t, "page")
	get.RequireResponseFields(t, "200", "result", "id", "name", "self")

	post := s.Operation(t, "POST", "/things/{id}")
	post.RequireRequestFields(t, "id", "name", "extra")

	// Every kind of drift must be reported.
	for name, check := range map[string]func(T){
		"missing operation":          func(t T) { s.Operation(t, "PUT", "/things/{id}") },
		"deprecated":                 func(t T) { s.Operation(t, "DELETE", "/things/{id}") },
		"missing parameter":          func(t T) { get.RequireParams(t, "per_page") },
		"missing field":              func(t T) { get.RequireResponseFields(t, "200", "colour") },
		"missing response":           func(t T) { get.RequireResponseFields(t, "404", "id") },
		"missing req. field":         func(t T) { post.RequireRequestFields(t, "colour") },
		"deprecated by availability": func(t T) { s.Operation(t, "GET", "/old") },
		"server moved":               func(t T) { s.RequireServer(t, "https://api.example.com/v3") },
	} {
		r := &recorder{}
		func() {
			defer func() { _ = recover() }() // Fatalf stops the check, like t.Fatalf would
			check(r)
		}()
		if !r.failed {
			t.Errorf("%s: expected the check to fail", name)
		}
	}
}

func TestNoticesSayWhatWhyReplacementAndWhen(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONTRACT_NOTICES", dir)
	s, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	s.provider, s.url = "Example", "https://example.com/openapi.yaml"
	s.Operation(&recorder{}, "GET", "/old")
	s.RequireServer(&recorder{}, "https://api.example.com/v3")
	s.RequireServer(t, "https://api.example.com/v4/") // still listed: no notice

	want := map[string][]string{
		"example-deprecates-get-old.md": {
			"Example deprecates GET /old\n",
			"**What:** `GET /old` (List old things)",
			"**Why:** This endpoint is deprecated in favor of GET /things/{id}.",
			"**Replacement:** This endpoint is deprecated in favor of GET /things/{id}.",
			"**When:** end of life 2027-06-30, sunset 2027-06-30",
			"**Source:** https://example.com/openapi.yaml",
		},
		"example-api-base-url-changed-from-https-api-example-com-v3.md": {
			"Example API base URL changed from https://api.example.com/v3\n",
			"It lists: https://api.example.com/v4.",
		},
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	if len(files) != len(want) {
		t.Fatalf("notices = %v, want %d", files, len(want))
	}
	for name, parts := range want {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("notice %s: %v", name, err)
		}
		for _, p := range parts {
			if !strings.Contains(string(b), p) {
				t.Errorf("%s does not contain %q:\n%s", name, p, b)
			}
		}
	}
}

func TestNoticeDefaultsWhenTheSpecSaysNothing(t *testing.T) {
	n := (&Spec{provider: "Example"}).deprecationNotice("DELETE /x", map[string]any{"deprecated": true})
	if n.why != "The spec gives no reason." || !strings.HasPrefix(n.replacement, "Not named in the spec") || n.when != "No removal date in the spec yet." {
		t.Errorf("notice = %+v", n)
	}
}

type recorder struct{ failed bool }

func (*recorder) Helper()                 {}
func (r *recorder) Errorf(string, ...any) { r.failed = true }
func (r *recorder) Fatalf(string, ...any) { r.failed = true; panic("fatal") }
