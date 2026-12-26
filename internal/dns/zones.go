package provider

import (
	"sort"
	"strings"
)

// ZoneFor returns the ID of the most specific zone (name -> ID) that contains host, or "" if
// none does. "a.sub.example.com" belongs to "sub.example.com" over "example.com", and
// "notexample.com" belongs to neither.
func ZoneFor(host string, zones map[string]string) string {
	bestName, bestID := "", ""
	for name, id := range zones {
		if (host == name || strings.HasSuffix(host, "."+name)) && len(name) > len(bestName) {
			bestName, bestID = name, id
		}
	}
	return bestID
}

// GroupByZone buckets hosts by zone ID. Hosts outside every zone are returned, sorted, in unmatched.
func GroupByZone(hosts map[string]bool, zones map[string]string) (byZone map[string]map[string]bool, unmatched []string) {
	byZone = make(map[string]map[string]bool)
	for host := range hosts {
		id := ZoneFor(host, zones)
		if id == "" {
			unmatched = append(unmatched, host)
			continue
		}
		if byZone[id] == nil {
			byZone[id] = make(map[string]bool)
		}
		byZone[id][host] = true
	}
	sort.Strings(unmatched)
	return byZone, unmatched
}

// IsAddressRecord reports whether a DNS record type points a name somewhere (A, AAAA or CNAME).
// Other records sharing a name, such as TXT, are never touched.
func IsAddressRecord(recordType string) bool {
	switch recordType {
	case "A", "AAAA", "CNAME":
		return true
	}
	return false
}

// CanBecome reports whether an existing record of type have may be rewritten into Meshpost's
// desired type want: the same type, or CNAME <-> A/AAAA, which cannot coexist on one name.
// A and AAAA never replace each other, so a hand-made record of the other family survives.
func CanBecome(have, want string) bool {
	return have == want || (IsAddressRecord(have) && (have == "CNAME") != (want == "CNAME"))
}
