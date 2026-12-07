package engine

import (
	"errors"
	"sync"
	"time"
)

var errCircuitOpen = errors.New("circuit breaker is open")

type breakerState uint8

const (
	breakerClosed breakerState = iota
	breakerOpen
	breakerHalfOpen
)

type breakerOutcome uint8

const (
	breakerNeutral breakerOutcome = iota
	breakerSuccess
	breakerFailure
)

type breakerPermit struct {
	generation uint64
	halfOpen   bool
}

type circuitBreaker struct {
	mu               sync.Mutex
	state            breakerState
	generation       uint64
	failures         int
	openUntil        time.Time
	halfOpenInFlight int
	failureThreshold int
	openDuration     time.Duration
	halfOpenMaxCalls int
}

func newCircuitBreaker(failureThreshold int, openDuration time.Duration, halfOpenMaxCalls int) *circuitBreaker {
	if failureThreshold <= 0 {
		failureThreshold = 5
	}
	if openDuration <= 0 {
		openDuration = 10 * time.Second
	}
	if halfOpenMaxCalls <= 0 {
		halfOpenMaxCalls = 1
	}
	return &circuitBreaker{
		failureThreshold: failureThreshold,
		openDuration:     openDuration,
		halfOpenMaxCalls: halfOpenMaxCalls,
	}
}

func (b *circuitBreaker) allow() (breakerPermit, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state == breakerOpen {
		if time.Now().Before(b.openUntil) {
			return breakerPermit{}, errCircuitOpen
		}
		b.state = breakerHalfOpen
		b.halfOpenInFlight = 0
		b.generation++
	}
	if b.state == breakerHalfOpen {
		if b.halfOpenInFlight >= b.halfOpenMaxCalls {
			return breakerPermit{}, errCircuitOpen
		}
		b.halfOpenInFlight++
		return breakerPermit{generation: b.generation, halfOpen: true}, nil
	}
	return breakerPermit{generation: b.generation}, nil
}

func (b *circuitBreaker) complete(permit breakerPermit, outcome breakerOutcome) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if permit.generation != b.generation {
		return
	}
	if b.state == breakerHalfOpen && permit.halfOpen {
		if b.halfOpenInFlight > 0 {
			b.halfOpenInFlight--
		}
		switch outcome {
		case breakerSuccess:
			// One successful probe is enough to close the breaker. Other probes
			// admitted in the same generation become stale and are ignored.
			b.state = breakerClosed
			b.failures = 0
			b.halfOpenInFlight = 0
			b.generation++
		case breakerFailure:
			b.openLocked(time.Now())
		}
		return
	}
	if b.state != breakerClosed || permit.halfOpen {
		return
	}
	switch outcome {
	case breakerSuccess:
		b.failures = 0
	case breakerFailure:
		b.failures++
		if b.failures >= b.failureThreshold {
			b.openLocked(time.Now())
		}
	}
}

func (b *circuitBreaker) openLocked(now time.Time) {
	b.state = breakerOpen
	b.openUntil = now.Add(b.openDuration)
	b.halfOpenInFlight = 0
	b.generation++
}

func (b *circuitBreaker) stateName() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch b.state {
	case breakerOpen:
		return "open"
	case breakerHalfOpen:
		return "half_open"
	default:
		return "closed"
	}
}
