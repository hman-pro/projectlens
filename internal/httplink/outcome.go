// Package httplink links HTTP callers to endpoints across a workspace's
// members. This file and its siblings hold the pure building blocks: outcome
// rules, the cutoff table, model availability, the failure breaker and cache
// keys.
package httplink

import (
	"strings"

	"github.com/hman-pro/projectlens/internal/httpeval"
)

// Label is a call's link outcome.
type Label string

const (
	Matched     Label = "matched"
	ModelLinked Label = "model_linked"
	Possible    Label = "possible"
	Unresolved  Label = "unresolved"
	External    Label = "external"
)

// Provenance and confidence class values stored with a link.
const (
	ProvRule       = "http_rule"
	ProvModel      = "http_model"
	ClassInferred  = "inferred"
	ClassAmbiguous = "ambiguous"
)

// Notes of an unresolved call that has no error reason.
const (
	NoteNone        = "none"
	NoteUnavailable = "model_unavailable"
	NoteOff         = "model_off"
)

// ModelState is whether the model step ran for a call.
type ModelState int

const (
	ModelOff ModelState = iota
	ModelUnavailable
	ModelAnswered
)

// ModelAnswer is the model's decision for one call.
type ModelAnswer struct {
	Choice    string  // endpoint identity, or "none"
	Score     float64 // probability of Choice
	ErrReason string  // printable reason when the decision failed; Choice is then ignored
}

// Inputs are everything that settles a call's outcome.
type Inputs struct {
	ExternalHost string // from ExternalHost(); non-empty means external
	RuleMatch    string // endpoint identity Rules settled to, or ""
	Model        ModelState
	Answer       ModelAnswer // read when Model == ModelAnswered
	Cutoff       float64
	HasCutoff    bool
}

// Outcome is a call's label with the values stored beside it.
type Outcome struct {
	Label            Label
	Provenance       string   // "" for unresolved
	Class            string   // "" for unresolved
	Confidence       *float64 // 1.0 for rule outcomes; the score for model outcomes and a "none"; nil otherwise
	EndpointIdentity string
	ExternalHost     string
	Note             string // unresolved only: NoteNone, an error reason, NoteUnavailable, NoteOff
}

func ptr(f float64) *float64 { return &f }

// Classify applies the outcome rules in order: external, matched, model,
// unresolved.
func Classify(in Inputs) Outcome {
	if in.ExternalHost != "" {
		return Outcome{Label: External, Provenance: ProvRule, Class: ClassInferred, Confidence: ptr(1), ExternalHost: in.ExternalHost}
	}
	if in.RuleMatch != "" {
		return Outcome{Label: Matched, Provenance: ProvRule, Class: ClassInferred, Confidence: ptr(1), EndpointIdentity: in.RuleMatch}
	}
	switch in.Model {
	case ModelAnswered:
		a := in.Answer
		switch {
		case a.ErrReason != "":
			return Outcome{Label: Unresolved, Note: a.ErrReason}
		case a.Choice == "":
			return Outcome{Label: Unresolved, Note: "reply has no choice"}
		case a.Choice == httpeval.NoneChoice:
			return Outcome{Label: Unresolved, Confidence: ptr(a.Score), Note: NoteNone}
		case in.HasCutoff && a.Score >= in.Cutoff:
			return Outcome{Label: ModelLinked, Provenance: ProvModel, Class: ClassInferred, Confidence: ptr(a.Score), EndpointIdentity: a.Choice}
		default:
			return Outcome{Label: Possible, Provenance: ProvModel, Class: ClassAmbiguous, Confidence: ptr(a.Score), EndpointIdentity: a.Choice}
		}
	case ModelUnavailable:
		return Outcome{Label: Unresolved, Note: NoteUnavailable}
	}
	return Outcome{Label: Unresolved, Note: NoteOff}
}

// ExternalHost is the call's absolute host, lower-cased, when its resolved
// URL names a host that no member's config names (FR-007); "" otherwise,
// including when the base does not resolve. Hosts compare
// case-insensitively, as HostMap.Place does; workspaceHosts are lower-cased.
func ExternalHost(c httpeval.Caller, workspaceHosts map[string]bool) string {
	if c.Res == nil {
		return ""
	}
	host := strings.ToLower(c.Res.Host)
	if c.Res.State == httpeval.StateSeveral {
		// A value set is external only when every value names one host.
		host = ""
		for i, v := range c.Res.Values {
			if v.Host == "" || i > 0 && !strings.EqualFold(v.Host, host) {
				return ""
			}
			host = strings.ToLower(v.Host)
		}
		if host == "" || workspaceHosts[host] {
			return ""
		}
		return host
	}
	if c.Res.Full == "" || host == "" || workspaceHosts[host] {
		return ""
	}
	return host
}
