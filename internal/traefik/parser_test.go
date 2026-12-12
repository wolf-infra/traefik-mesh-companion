package traefik

import (
	"reflect"
	"testing"
)

func TestParseRule(t *testing.T) {
	tests := []struct {
		name          string
		rule          string
		expectedHosts []string
		expectedPaths []string
	}{
		{
			name:          "Empty Rule",
			rule:          "",
			expectedHosts: nil,
			expectedPaths: nil,
		},
		{
			name:          "Irrelevant Matcher (Ignored)",
			rule:          "Headers(`Foo`, `Bar`)",
			expectedHosts: nil,
			expectedPaths: nil,
		},
		{
			name:          "Standard Backticks",
			rule:          "Host(`app.local`)",
			expectedHosts: []string{"app.local"},
			expectedPaths: nil,
		},
		{
			name:          "Double Quotes",
			rule:          `Host("app.local")`,
			expectedHosts: []string{"app.local"},
			expectedPaths: nil,
		},
		{
			name:          "Single Quotes",
			rule:          "Host('app.local')",
			expectedHosts: []string{"app.local"},
			expectedPaths: nil,
		},
		{
			name:          "Multiple Domains in One Block",
			rule:          "Host(`app1.local`, `app2.local`)",
			expectedHosts: []string{"app1.local", "app2.local"},
			expectedPaths: nil,
		},
		{
			name:          "Multiple Host Blocks (OR)",
			rule:          "Host(`app1.local`) || Host(`app2.local`)",
			expectedHosts: []string{"app1.local", "app2.local"},
			expectedPaths: nil,
		},
		{
			name:          "PathPrefix Extraction",
			rule:          "PathPrefix(`/api`)",
			expectedHosts: nil,
			expectedPaths: []string{"/api"},
		},
		{
			name:          "Exact Path Extraction",
			rule:          "Path(`/health`)",
			expectedHosts: nil,
			expectedPaths: []string{"/health"},
		},
		{
			name:          "Host AND PathPrefix",
			rule:          "Host(`app.local`) && PathPrefix(`/api`)",
			expectedHosts: []string{"app.local"},
			expectedPaths: []string{"/api"},
		},
		{
			name:          "Complex Nested Logic",
			rule:          "(Host(`a.local`) || Host(`b.local`)) && (PathPrefix(`/v1`) || Path(`/v2`))",
			expectedHosts: []string{"a.local", "b.local"},
			expectedPaths: []string{"/v1", "/v2"},
		},
		{
			name:          "Messy Spacing Resilience",
			rule:          "Host( `app.local` ,  `app.remote` ) && PathPrefix( `/api` )",
			expectedHosts: []string{"app.local", "app.remote"},
			expectedPaths: []string{"/api"},
		},
		{
			name:          "Mixed Matchers (Extract only what we need)",
			rule:          "Host(`app.local`) && Headers(`Auth`, `true`) && PathPrefix(`/api`)",
			expectedHosts: []string{"app.local"},
			expectedPaths: []string{"/api"},
		},
		{
			name:          "Ensure HostRegexp is safely bypassed",
			rule:          "HostRegexp(`{subdomain:[a-z]+}.app.local`)",
			expectedHosts: nil, // We only care about static Host() routing
			expectedPaths: nil,
		},
		{
			name:          "Paths keep their order of appearance",
			rule:          "Path(`/health`) || PathPrefix(`/api`)",
			expectedHosts: nil,
			expectedPaths: []string{"/health", "/api"},
		},
		{
			name:          "Negated Host is skipped",
			rule:          "Host(`app.local`) && !Host(`admin.app.local`)",
			expectedHosts: []string{"app.local"},
			expectedPaths: nil,
		},
		{
			name:          "Negation with spaces is skipped",
			rule:          "PathPrefix(`/`) && ! PathPrefix(`/admin`)",
			expectedHosts: nil,
			expectedPaths: []string{"/"},
		},
		{
			name:          "Negated group is not interpreted (only direct negation is)",
			rule:          "!(Host(`a.local`))",
			expectedHosts: []string{"a.local"},
			expectedPaths: nil,
		},
		{
			name:          "Lowercase matcher names are accepted",
			rule:          "host(`app.local`) && pathprefix(`/x`)",
			expectedHosts: []string{"app.local"},
			expectedPaths: []string{"/x"},
		},
		{
			name:          "Look-alike matcher names are ignored",
			rule:          "XHost(`a.local`) || HostSNI(`b.local`) || PathRegexp(`^/v[0-9]+`) || ClientIP(`10.0.0.0/8`)",
			expectedHosts: nil,
			expectedPaths: nil,
		},
		{
			name:          "Empty arguments are dropped",
			rule:          "Host(``, `app.local`, ` `) && Path()",
			expectedHosts: []string{"app.local"},
			expectedPaths: nil,
		},
		{
			name:          "Duplicate hosts are kept (deduplication happens later)",
			rule:          "Host(`a.local`) || Host(`a.local`)",
			expectedHosts: []string{"a.local", "a.local"},
			expectedPaths: nil,
		},
		{
			name:          "Whitespace-only rule",
			rule:          "   ",
			expectedHosts: nil,
			expectedPaths: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hosts, paths := ParseRule(tt.rule)

			if !reflect.DeepEqual(hosts, tt.expectedHosts) {
				t.Errorf("\nHosts mismatch for rule: %s\nExpected: %v\nGot:      %v", tt.rule, tt.expectedHosts, hosts)
			}

			if !reflect.DeepEqual(paths, tt.expectedPaths) {
				t.Errorf("\nPaths mismatch for rule: %s\nExpected: %v\nGot:      %v", tt.rule, tt.expectedPaths, paths)
			}
		})
	}
}
