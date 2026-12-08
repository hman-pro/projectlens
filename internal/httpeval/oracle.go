package httpeval

import "hash/fnv"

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
