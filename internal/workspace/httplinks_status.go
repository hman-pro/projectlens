package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/hman-pro/projectlens/internal/httplink"
	"github.com/hman-pro/projectlens/internal/storage"
)

// HTTPLinkRunView is the HTTP link step's state, shared by get_http_links
// (link_run), index_status.http_links and lens status --json http_links
// (contracts/mcp-tools.md, contracts/cli.md). Status and Error come from the
// latest run row; Counts, Model and Members from the latest completed one
// (absent when there is none).
type HTTPLinkRunView struct {
	RunID       int64                     `json:"run_id"`
	Trigger     string                    `json:"trigger"`
	Status      string                    `json:"status"`
	Error       string                    `json:"error,omitempty"`
	StartedAt   string                    `json:"started_at"`
	CompletedAt string                    `json:"completed_at"`
	Counts      *HTTPLinkCounts           `json:"counts,omitempty"`
	Model       *HTTPLinkModel            `json:"model,omitempty"`
	Members     map[string]HTTPLinkMember `json:"members,omitempty"`
	// HostMap says whether the run used a declared host map; absent without a
	// completed run or for a run from before the host map.
	HostMap *HTTPLinkHostMap `json:"host_map,omitempty"`
}

// HTTPLinkHostMap is the host map a link run used (spec 010 FR-015).
type HTTPLinkHostMap = httplink.HostMapSummary

// HTTPLinkPathStates counts a member's calls by path state.
type HTTPLinkPathStates = httplink.PathStates

// HTTPLinkOpenReasons counts a member's calls by open reason.
type HTTPLinkOpenReasons = httplink.OpenReasons

// HTTPLinkCounts are the calls per outcome.
type HTTPLinkCounts struct {
	Matched     int `json:"matched"`
	ModelLinked int `json:"model_linked"`
	Possible    int `json:"possible"`
	Unresolved  int `json:"unresolved"`
	External    int `json:"external"`
}

// HTTPLinkModel is the model step's state in a link run; Cutoff is null when
// none is recorded.
type HTTPLinkModel struct {
	Name      string   `json:"name"`
	Digest    string   `json:"digest"`
	Available bool     `json:"available"`
	Enabled   bool     `json:"enabled"`
	Cutoff    *float64 `json:"cutoff"`
}

// HTTPLinkMember is a member's facts commit in the run, or NoFacts. PathStates
// counts its calls by path state (nil in a run from before spec 010);
// PathSources is false when its facts predate path sources.
type HTTPLinkMember struct {
	FactsCommit string              `json:"facts_commit,omitempty"`
	NoFacts     bool                `json:"no_facts,omitempty"`
	PathStates  *HTTPLinkPathStates `json:"path_states,omitempty"`
	// OpenReasons and ValueSets are written with PathStates; ValueSets is
	// false when the member's facts predate value sets.
	OpenReasons *HTTPLinkOpenReasons `json:"open_reasons,omitempty"`
	PathSources bool                 `json:"path_sources,omitempty"`
	ValueSets   bool                 `json:"value_sets,omitempty"`
}

// MarshalJSON writes path_sources whenever path_states is present, false
// included (contracts/cli.md); a member without path states writes neither.
func (m HTTPLinkMember) MarshalJSON() ([]byte, error) {
	if m.NoFacts {
		return []byte(`{"no_facts":true}`), nil
	}
	if m.PathStates == nil {
		return json.Marshal(struct {
			FactsCommit string `json:"facts_commit,omitempty"`
		}{m.FactsCommit})
	}
	var reasons HTTPLinkOpenReasons
	if m.OpenReasons != nil {
		reasons = *m.OpenReasons
	}
	return json.Marshal(struct {
		FactsCommit string              `json:"facts_commit,omitempty"`
		PathStates  HTTPLinkPathStates  `json:"path_states"`
		OpenReasons HTTPLinkOpenReasons `json:"open_reasons"`
		PathSources bool                `json:"path_sources"`
		ValueSets   bool                `json:"value_sets"`
	}{m.FactsCommit, *m.PathStates, reasons, m.PathSources, m.ValueSets})
}

// NewHTTPLinkRunView combines the latest run row with the latest completed
// one (done; hasDone false when there is none, so counts are absent). A
// summary that does not parse leaves its parts out.
func NewHTTPLinkRunView(latest, done storage.HTTPLinkRun, hasDone bool) *HTTPLinkRunView {
	v := &HTTPLinkRunView{RunID: latest.ID, Trigger: latest.Trigger, Status: latest.Status,
		StartedAt: latest.StartedAt.UTC().Format(time.RFC3339), CompletedAt: latest.CompletedAt.UTC().Format(time.RFC3339)}
	var ls struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(latest.Summary, &ls); err == nil {
		v.Error = ls.Error
	}
	if !hasDone {
		return v
	}
	var ds struct {
		Counts  *HTTPLinkCounts           `json:"counts"`
		Model   *HTTPLinkModel            `json:"model"`
		Members map[string]HTTPLinkMember `json:"members"`
		HostMap *HTTPLinkHostMap          `json:"host_map"`
	}
	if err := json.Unmarshal(done.Summary, &ds); err != nil {
		slog.Warn("http link run summary unreadable", "run", done.ID, "error", err)
		return v
	}
	v.Counts, v.Model, v.Members, v.HostMap = ds.Counts, ds.Model, ds.Members, ds.HostMap
	return v
}

// ReadHTTPLinkRunView builds the view inside a catalog snapshot; nil before
// the first run.
func ReadHTTPLinkRunView(ctx context.Context, r *storage.HTTPLinkReader) (*HTTPLinkRunView, error) {
	latest, ok, err := r.LatestRun(ctx)
	if err != nil || !ok {
		return nil, err
	}
	done, hasDone := latest, latest.Status == "completed"
	if !hasDone {
		if done, hasDone, err = r.LatestCompletedRun(ctx); err != nil {
			return nil, err
		}
	}
	return NewHTTPLinkRunView(latest, done, hasDone), nil
}

// LatestHTTPLinkRunView returns the catalog's latest HTTP link run, or nil
// when it has none (or there is no catalog).
func LatestHTTPLinkRunView(ctx context.Context, catalog *storage.DB) (*HTTPLinkRunView, error) {
	if catalog == nil {
		return nil, nil
	}
	var v *HTTPLinkRunView
	err := catalog.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		var err error
		v, err = ReadHTTPLinkRunView(ctx, r)
		return err
	})
	if errors.Is(err, storage.ErrHTTPLinkTablesMissing) {
		// An unmigrated catalog has no run; status must still print so the
		// user learns to migrate.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("latest http link run: %w", err)
	}
	return v, nil
}

// Line is the one-line text form used by index_status and lens status:
// run <id> <status> at <time>: <counts>; model <name> <available|unavailable|off>.
func (v *HTTPLinkRunView) Line() string {
	var b strings.Builder
	fmt.Fprintf(&b, "run %d %s at %s", v.RunID, v.Status, v.CompletedAt)
	if v.Error != "" {
		fmt.Fprintf(&b, " (%s)", v.Error)
	}
	if c := v.Counts; c != nil {
		fmt.Fprintf(&b, ": matched %d, model_linked %d, possible %d, unresolved %d, external %d",
			c.Matched, c.ModelLinked, c.Possible, c.Unresolved, c.External)
	}
	if m := v.Model; m != nil {
		state := "unavailable"
		switch {
		case !m.Enabled:
			state = "off"
		case m.Available:
			state = "available"
		}
		fmt.Fprintf(&b, "; model %s %s", m.Name, state)
	}
	return b.String()
}

// DetailLines are the host map line and one path-state line per counted
// member (slug order), for lens status and index_status text; empty when the
// run summary predates them.
func (v *HTTPLinkRunView) DetailLines() []string {
	var out []string
	if v.HostMap != nil {
		out = append(out, v.HostMap.HostMapText())
	}
	slugs := make([]string, 0, len(v.Members))
	for slug, m := range v.Members {
		if !m.NoFacts && m.PathStates != nil {
			slugs = append(slugs, slug)
		}
	}
	sort.Strings(slugs)
	for _, slug := range slugs {
		m := v.Members[slug]
		var reasons HTTPLinkOpenReasons
		if m.OpenReasons != nil {
			reasons = *m.OpenReasons
		}
		out = append(out, httplink.PathStatesLine(slug, *m.PathStates, reasons, m.PathSources, m.ValueSets))
	}
	return out
}
