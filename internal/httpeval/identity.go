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
