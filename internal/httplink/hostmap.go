package httplink

import (
	"strings"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/httpeval"
)

// HostMap is the declared host map (spec 010 FR-012, FR-013): which hosts and
// config keys name which workspace member. The zero value declares nothing
// and places no call.
type HostMap struct {
	hosts   map[string]string // lower-cased host -> member
	keys    map[string]string // config key (exact) -> member
	entries int
}

// NewHostMap builds the map from the workspace config's entries; hosts are
// already reduced and lower-cased by config.Load, and are lower-cased again
// here so a hand-built entry still matches case-insensitively.
func NewHostMap(entries []config.HTTPMemberHosts) HostMap {
	m := HostMap{hosts: map[string]string{}, keys: map[string]string{}, entries: len(entries)}
	for _, e := range entries {
		for _, h := range e.Hosts {
			m.hosts[strings.ToLower(h)] = e.Member
		}
		for _, k := range e.ConfigKeys {
			m.keys[k] = e.Member
		}
	}
	return m
}

// Declared reports whether the workspace declares a host map.
func (m HostMap) Declared() bool { return m.entries > 0 }

// Entries is the number of entries in the map.
func (m HostMap) Entries() int { return m.entries }

// Hosts is the set of declared hosts; they count as workspace hosts, so a
// call to one is never external.
func (m HostMap) Hosts() map[string]bool {
	out := make(map[string]bool, len(m.hosts))
	for h := range m.hosts {
		out[h] = true
	}
	return out
}

// Place returns the member the call's resolved base names: its host
// (case-insensitive) or the config key its base came from (exact) matches an
// entry. A call matching entries of two members is placed nowhere, and
// nothing is inferred without a match (FR-013). A several call is placed only
// when all its values share one host.
func (m HostMap) Place(res httpeval.Resolution) (member string, ok bool) {
	found := map[string]bool{}
	host := res.Host
	if res.State == httpeval.StateSeveral {
		// Place only when every value names the same host (spec 011 FR-013).
		for _, v := range res.Values {
			if !strings.EqualFold(v.Host, res.Values[0].Host) {
				return "", false
			}
		}
		host = ""
		if len(res.Values) > 0 {
			host = res.Values[0].Host
		}
	}
	for _, h := range []string{res.BaseHost, host} {
		if mem, hit := m.hosts[strings.ToLower(h)]; hit && h != "" {
			found[mem] = true
		}
	}
	if mem, hit := m.keys[res.BaseKey]; hit && res.BaseKey != "" {
		found[mem] = true
	}
	if len(found) != 1 {
		return "", false
	}
	for mem := range found {
		return mem, true
	}
	return "", false
}
