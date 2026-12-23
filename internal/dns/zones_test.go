package provider

import (
	"reflect"
	"testing"
)

var testZones = map[string]string{
	"example.com":     "z1",
	"sub.example.com": "z2",
	"other.org":       "z3",
}

func TestZoneFor(t *testing.T) {
	tests := []struct {
		host  string
		zones map[string]string
		want  string
	}{
		{"app.example.com", testZones, "z1"},
		{"example.com", testZones, "z1"},
		{"a.b.c.example.com", testZones, "z1"},
		{"a.sub.example.com", testZones, "z2"},
		{"sub.example.com", testZones, "z2"},
		{"x.other.org", testZones, "z3"},
		{"notexample.com", testZones, ""},
		{"app.notexample.com", testZones, ""},
		{"example.com.evil.net", testZones, ""},
		{"unknown.net", testZones, ""},
		{"", testZones, ""},
		{"app.example.com", nil, ""},
		{"app.example.com", map[string]string{}, ""},
	}
	for _, tc := range tests {
		if got := ZoneFor(tc.host, tc.zones); got != tc.want {
			t.Errorf("ZoneFor(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestGroupByZone(t *testing.T) {
	tests := []struct {
		name          string
		hosts         map[string]bool
		zones         map[string]string
		wantByZone    map[string]map[string]bool
		wantUnmatched []string
	}{
		{
			name:       "no hosts",
			hosts:      nil,
			zones:      testZones,
			wantByZone: map[string]map[string]bool{},
		},
		{
			name:       "hosts across zones",
			hosts:      set("a.example.com", "b.example.com", "c.sub.example.com", "d.other.org"),
			zones:      testZones,
			wantByZone: map[string]map[string]bool{"z1": set("a.example.com", "b.example.com"), "z2": set("c.sub.example.com"), "z3": set("d.other.org")},
		},
		{
			name:          "unmatched hosts are reported sorted",
			hosts:         set("z.unknown.net", "a.example.com", "notexample.com"),
			zones:         testZones,
			wantByZone:    map[string]map[string]bool{"z1": set("a.example.com")},
			wantUnmatched: []string{"notexample.com", "z.unknown.net"},
		},
		{
			name:          "no zones",
			hosts:         set("a.example.com"),
			zones:         nil,
			wantByZone:    map[string]map[string]bool{},
			wantUnmatched: []string{"a.example.com"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			byZone, unmatched := GroupByZone(tc.hosts, tc.zones)
			if !reflect.DeepEqual(byZone, tc.wantByZone) {
				t.Errorf("byZone = %v, want %v", byZone, tc.wantByZone)
			}
			if !reflect.DeepEqual(unmatched, tc.wantUnmatched) {
				t.Errorf("unmatched = %v, want %v", unmatched, tc.wantUnmatched)
			}
		})
	}
}

func TestIsAddressRecord(t *testing.T) {
	for typ, want := range map[string]bool{
		"A": true, "AAAA": true, "CNAME": true,
		"TXT": false, "MX": false, "SRV": false, "NS": false, "CAA": false, "": false, "a": false,
	} {
		if got := IsAddressRecord(typ); got != want {
			t.Errorf("IsAddressRecord(%q) = %v, want %v", typ, got, want)
		}
	}
}

func TestCanBecome(t *testing.T) {
	for _, tc := range []struct {
		have, want string
		ok         bool
	}{
		{"A", "A", true}, {"AAAA", "AAAA", true}, {"CNAME", "CNAME", true},
		{"CNAME", "A", true}, {"CNAME", "AAAA", true}, {"A", "CNAME", true}, {"AAAA", "CNAME", true},
		{"AAAA", "A", false}, {"A", "AAAA", false},
		{"TXT", "A", false}, {"TXT", "CNAME", false}, {"MX", "CNAME", false},
	} {
		if got := CanBecome(tc.have, tc.want); got != tc.ok {
			t.Errorf("CanBecome(%q, %q) = %v, want %v", tc.have, tc.want, got, tc.ok)
		}
	}
}
