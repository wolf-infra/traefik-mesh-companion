//go:build contract

package contracttest

import "testing"

const sample = `
openapi: 3.0.0
paths:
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
		"missing operation":  func(t T) { s.Operation(t, "PUT", "/things/{id}") },
		"deprecated":         func(t T) { s.Operation(t, "DELETE", "/things/{id}") },
		"missing parameter":  func(t T) { get.RequireParams(t, "per_page") },
		"missing field":      func(t T) { get.RequireResponseFields(t, "200", "colour") },
		"missing response":   func(t T) { get.RequireResponseFields(t, "404", "id") },
		"missing req. field": func(t T) { post.RequireRequestFields(t, "colour") },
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

type recorder struct{ failed bool }

func (*recorder) Helper()                 {}
func (r *recorder) Errorf(string, ...any) { r.failed = true }
func (r *recorder) Fatalf(string, ...any) { r.failed = true; panic("fatal") }
