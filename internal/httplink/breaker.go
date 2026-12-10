package httplink

import (
	"context"
	"errors"

	"github.com/hman-pro/projectlens/internal/httpeval"
)

// BreakerLimit is the consecutive outage count that trips the breaker.
const BreakerLimit = 3

// TrippedReason is the printable reason when the breaker trips.
const TrippedReason = "3 consecutive timeouts"

// Breaker trips after Limit consecutive outage errors (timeout or no connection).
type Breaker struct {
	Limit int
	n     int
}

// Record notes one decision result; nil or a non-outage error resets the count.
func (b *Breaker) Record(err error) (tripped bool) {
	if !IsOutage(err) {
		b.n = 0
		return false
	}
	b.n++
	return b.n >= b.Limit
}

// IsOutage reports a timeout or a missing connection to the model service.
func IsOutage(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, httpeval.ErrUnavailable) ||
		httpeval.ErrorReason(err) == "no answer within the time limit"
}
