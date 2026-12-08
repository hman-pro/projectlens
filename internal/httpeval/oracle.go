package httpeval

import (
	"fmt"
	"hash/fnv"
)

// OracleSlots is how many leading candidates an oracle run keeps the answer
// within: the smallest option limit (16) minus the "none" option, so the
// answer is never cut by the decider's cap (spec 008 research R2).
const OracleSlots = 15

// oracleIndex picks a stable slot in [0, slots) for a caller (FNV-32a over its
// id), so repeated runs place the same answer in the same position (R1).
func oracleIndex(callerID string, slots int) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(callerID))
	return int(h.Sum32() % uint32(slots))
}

// placeAnswer makes sure want is among the first OracleSlots candidates. A
// candidate with want's id anywhere counts as listed. When listed in the
// first OracleSlots, cands is returned unchanged. Otherwise a fresh list is
// built with want at oracleIndex(callerID, slots), the others keeping their
// relative order; cands is never modified or aliased in that case.
func placeAnswer(cands []Endpoint, want Endpoint, callerID string) ([]Endpoint, bool) {
	id := want.ID()
	at := -1
	for i, c := range cands {
		if c.ID() == id {
			at = i
			break
		}
	}
	if at >= 0 && at < OracleSlots {
		return cands, false
	}
	rest := make([]Endpoint, 0, len(cands))
	switch {
	case at >= 0:
		want = cands[at] // re-insert the listed candidate itself (FR-004)
		rest = append(rest, cands[:at]...)
		rest = append(rest, cands[at+1:]...)
	case len(cands) >= ShortlistSize:
		rest = append(rest, cands[:len(cands)-1]...)
	default:
		rest = append(rest, cands...)
	}
	slots := min(OracleSlots, len(rest)+1)
	i := oracleIndex(callerID, slots)
	out := make([]Endpoint, 0, len(rest)+1)
	out = append(out, rest[:i]...)
	out = append(out, want)
	out = append(out, rest[i:]...)
	return out, true
}

// oracleConflicts refuses an oracle run in which one caller has live cases
// with different expects: one question per caller cannot place two answers.
// Live means the caller was extracted and the expect is an extracted endpoint
// or none; stale cases are ignored. The expects are named in cases-file order.
func oracleConflicts(cf CaseFile, epSpans map[string]Span, callers []Caller) error {
	extracted := make(map[string]bool, len(callers))
	for _, cl := range callers {
		extracted[cl.ID()] = true
	}
	first := map[string]string{}
	for _, cs := range cf.Cases {
		if !extracted[cs.Caller] {
			continue
		}
		if _, ok := epSpans[cs.Expect]; !ok && cs.Expect != NoneChoice {
			continue
		}
		prev, seen := first[cs.Caller]
		if !seen {
			first[cs.Caller] = cs.Expect
		} else if prev != cs.Expect {
			return fmt.Errorf("eval-http: --oracle: caller %s has cases expecting both %s and %s", cs.Caller, prev, cs.Expect)
		}
	}
	return nil
}
