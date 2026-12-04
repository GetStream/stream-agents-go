package stream

import (
	"math"
	"slices"
	"sync"
	"time"
)

// timingsKept is how many of the latest hosted calls the p99 is taken over, so one slow
// morning does not stay in it for the life of the worker.
const timingsKept = 1000

// toolCallStats is how the hosted calls answered so far went, for the log. Safe for use by
// every call's goroutine at once.
type toolCallStats struct {
	mu      sync.Mutex
	handled int
	errors  int
	total   time.Duration
	// recent is the latest timingsKept durations, oldest overwritten first.
	recent []time.Duration
	oldest int
	// summarized is handled when the last summary was taken, so a quiet worker repeats
	// nothing.
	summarized int
}

// toolCallSummary is every hosted call so far, as one log line says it.
type toolCallSummary struct {
	handled int
	errors  int
	average time.Duration
	p99     time.Duration
	// successRate is the share that did not fail, as a percentage rounded down to a tenth,
	// so a worker with one failure in a thousand never reads 100.
	successRate float64
}

// add records one answered call.
func (s *toolCallStats) add(took time.Duration, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handled++
	s.total += took
	if failed {
		s.errors++
	}
	if len(s.recent) < timingsKept {
		s.recent = append(s.recent, took)
		return
	}
	s.recent[s.oldest] = took
	s.oldest = (s.oldest + 1) % timingsKept
}

// summary is every call so far, or false when none was answered since the last one.
func (s *toolCallStats) summary() (toolCallSummary, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handled == s.summarized {
		return toolCallSummary{}, false
	}
	s.summarized = s.handled
	sorted := slices.Clone(s.recent)
	slices.Sort(sorted)
	return toolCallSummary{
		handled:     s.handled,
		errors:      s.errors,
		average:     s.total / time.Duration(s.handled),
		p99:         sorted[int(math.Ceil(float64(len(sorted))*0.99))-1],
		successRate: math.Floor(float64(s.handled-s.errors)/float64(s.handled)*1000) / 10,
	}, true
}

// rounded rounds a duration to what a person reads in a log: 1.2s, 3.4ms, 42ms.
func rounded(took time.Duration) time.Duration {
	switch {
	case took >= time.Second:
		return took.Round(100 * time.Millisecond)
	case took < 10*time.Millisecond:
		return took.Round(100 * time.Microsecond)
	default:
		return took.Round(time.Millisecond)
	}
}
