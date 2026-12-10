package httplink

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"

	"github.com/hman-pro/projectlens/internal/httpeval"
)

// Summary is one link step's result: the `lens index-links --json` object of
// contracts/cli.md, also stored in http_link_runs.summary with its run_id
// (storage sets it to the run row's id). A failed run's stored summary adds
// "error" and holds whatever counts were reached.
type Summary struct {
	Workspace  string                   `json:"workspace"`
	RunID      int64                    `json:"run_id"`
	Trigger    string                   `json:"trigger"`
	Counts     Counts                   `json:"counts"`
	Decisions  Decisions                `json:"decisions"`
	Model      ModelSummary             `json:"model"`
	Redaction  Redaction                `json:"redaction"`
	Members    map[string]MemberSummary `json:"members"`
	DurationMS int64                    `json:"duration_ms"`
	// Error is set only on a failed run's stored summary (Ruling R-i).
	Error string `json:"error,omitempty"`
}

// Counts are the calls per outcome; every label is present, zero included.
type Counts struct {
	Matched     int `json:"matched"`
	ModelLinked int `json:"model_linked"`
	Possible    int `json:"possible"`
	Unresolved  int `json:"unresolved"`
	External    int `json:"external"`
}

// add counts one call with the label.
func (c *Counts) add(l Label) {
	switch l {
	case Matched:
		c.Matched++
	case ModelLinked:
		c.ModelLinked++
	case Possible:
		c.Possible++
	case External:
		c.External++
	default:
		c.Unresolved++
	}
}

// Decisions counts model decisions: Sent were answered by the model this
// run, Reused came from the cache, Errors are failed answers (never cached).
type Decisions struct {
	Sent   int `json:"sent"`
	Reused int `json:"reused"`
	Errors int `json:"errors"`
}

// ModelSummary is the model step's state: Reason is set when it is enabled
// but unavailable; Cutoff is nil when no cutoff is recorded for the model's
// name and digest.
type ModelSummary struct {
	Name      string   `json:"name"`
	Digest    string   `json:"digest"`
	Enabled   bool     `json:"enabled"`
	Available bool     `json:"available"`
	Reason    string   `json:"reason"`
	Cutoff    *float64 `json:"cutoff"`
}

// Redaction sums what was dropped or redacted: config values dropped by the
// secret-key rule and the facts' and this run's URL strips and masks.
type Redaction struct {
	ConfigDropped int `json:"config_dropped"`
	Stripped      int `json:"stripped"`
	Masked        int `json:"masked"`
}

// PathStates counts a member's calls by path state.
type PathStates struct {
	Resolved   int `json:"resolved"`
	Partial    int `json:"partial"`
	Unresolved int `json:"unresolved"`
}

// add counts one call with the state; anything but resolved or partial is
// unresolved.
func (p *PathStates) add(state string) {
	switch state {
	case httpeval.StateResolved:
		p.Resolved++
	case httpeval.StatePartial:
		p.Partial++
	default:
		p.Unresolved++
	}
}

// MemberSummary is a member's facts commit, or NoFacts for a member without
// stored HTTP facts. It marshals to a facts commit or to no_facts, never both.
// PathStates counts the member's calls by path state (nil when not counted:
// then it and PathSources are not written); PathSources is false when the
// member's facts are of extractor version 1, which stored no path source.
type MemberSummary struct {
	FactsCommit string      `json:"facts_commit,omitempty"`
	NoFacts     bool        `json:"no_facts,omitempty"`
	PathStates  *PathStates `json:"path_states,omitempty"`
	PathSources bool        `json:"path_sources,omitempty"`
}

// MarshalJSON writes {"no_facts": true} or {"facts_commit": "..."} (an empty
// commit included), never both, and for a member with facts the path_states
// and path_sources keys when PathStates is set.
func (m MemberSummary) MarshalJSON() ([]byte, error) {
	if m.NoFacts {
		return []byte(`{"no_facts":true}`), nil
	}
	if m.PathStates == nil {
		return json.Marshal(struct {
			FactsCommit string `json:"facts_commit"`
		}{m.FactsCommit})
	}
	return json.Marshal(struct {
		FactsCommit string     `json:"facts_commit"`
		PathStates  PathStates `json:"path_states"`
		PathSources bool       `json:"path_sources"`
	}{m.FactsCommit, *m.PathStates, m.PathSources})
}

// CountsText is the counts as one phrase, e.g. "4 matched, 0 model_linked,
// 1 possible, 2 unresolved, 1 external".
func (s Summary) CountsText() string {
	c := s.Counts
	return fmt.Sprintf("%d %s, %d %s, %d %s, %d %s, %d %s", c.Matched, Matched, c.ModelLinked, ModelLinked,
		c.Possible, Possible, c.Unresolved, Unresolved, c.External, External)
}

// ModelText is "available", "unavailable: <reason>" or "off".
func (s Summary) ModelText() string {
	switch {
	case !s.Model.Enabled:
		return "off"
	case s.Model.Available:
		return "available"
	}
	return "unavailable: " + s.Model.Reason
}

// WriteText renders the summary as text: the counts, the decisions, the
// model, and one line per member without facts (slug order).
func (s Summary) WriteText(w io.Writer) error {
	model := s.ModelText()
	if s.Model.Enabled && s.Model.Available {
		if s.Model.Cutoff != nil {
			model += ", cutoff " + strconv.FormatFloat(*s.Model.Cutoff, 'g', -1, 64)
		} else {
			model += ", no cutoff"
		}
	}
	d := s.Decisions
	if _, err := fmt.Fprintf(w, "http links: %s\ndecisions: %d sent, %d reused, %d errors\nmodel %s: %s\n",
		s.CountsText(), d.Sent, d.Reused, d.Errors, s.Model.Name, model); err != nil {
		return fmt.Errorf("httplink: write summary: %w", err)
	}
	var missing []string
	for slug, m := range s.Members {
		if m.NoFacts {
			missing = append(missing, slug)
		}
	}
	sort.Strings(missing)
	for _, slug := range missing {
		if _, err := fmt.Fprintf(w, "%s: no HTTP facts, re-index\n", slug); err != nil {
			return fmt.Errorf("httplink: write summary: %w", err)
		}
	}
	return nil
}
