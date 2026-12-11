package httpeval

import "strings"

// EndpointKey is an endpoint's identity within its member (research R3):
// "<route>|<handler>", the route normalised (case-folded where routes match
// case-insensitively, C#) and the handler text with whitespace collapsed.
// File, line and method are not part of it, so it survives line moves and
// re-indexes, and one handler registered under several methods is one key.
func EndpointKey(e Endpoint) string {
	route := e.Norm
	if route == "" {
		route = Normalize(e.Template)
	}
	if foldsCase(e) {
		route = strings.ToLower(route)
	}
	return route + "|" + collapse(e.Handler)
}

// EndpointIdentity is the workspace-wide endpoint identity:
// "<member>|<EndpointKey>".
func EndpointIdentity(member, key string) string { return member + "|" + key }

// DedupeByIdentity keeps the first (best-ranked) endpoint of each identity in
// a shortlist (spec 009 ruling R-b) and returns the identities in rank order.
func DedupeByIdentity(short []Endpoint) ([]Endpoint, []string) {
	seen := make(map[string]bool, len(short))
	var eps []Endpoint
	var ids []string
	for _, e := range short {
		id := EndpointIdentity(e.Member, EndpointKey(e))
		if seen[id] {
			continue
		}
		seen[id] = true
		eps = append(eps, e)
		ids = append(ids, id)
	}
	return eps, ids
}

// IdentityOf maps a decider's choice (a candidate id member:file:line) to the
// identity of the first candidate with that id; "" when none has it.
func IdentityOf(choice string, cands []Endpoint, ids []string) string {
	for i, e := range cands {
		if e.ID() == choice {
			return ids[i]
		}
	}
	return ""
}
