// Package timer manages one-shot and repeating timers for Session.
package timer

import (
	"sync"
	"time"
)

// Event is sent when a timer fires.
type Event struct {
	ID int
}

// Service manages timed wake-ups with full lifecycle ownership.
// It owns: ID generation, scheduling, repeating logic, cancellation.
// Uses fixed-interval semantics: repeating timers reschedule immediately on fire.
type Service struct {
	events   chan<- Event
	timers   map[int]*entry
	nextID   int
	mu       sync.Mutex
	done     chan struct{}
	stopOnce sync.Once
}

type entry struct {
	interval time.Duration // 0 = one-shot, >0 = repeating
	deadline time.Time     // next wake-up, including the monotonic clock reading
	timer    *time.Timer
}

// NewService creates a timer service that sends fired timer events.
func NewService(events chan<- Event) *Service {
	return &Service{
		events: events,
		timers: make(map[int]*entry),
		done:   make(chan struct{}),
	}
}

// Stop cancels all timers and releases any fire goroutines blocked on
// event delivery. Call when the event consumer shuts down; the service
// must not be reused afterwards.
func (s *Service) Stop() {
	s.stopOnce.Do(func() {
		close(s.done)
	})
	s.CancelAll()
}

// After schedules a one-shot timer. Returns the timer ID.
func (s *Service) After(d time.Duration) int {
	return s.schedule(d, 0)
}

// Every schedules a repeating timer. Returns the timer ID.
func (s *Service) Every(d time.Duration) int {
	return s.schedule(d, d)
}

// Remaining returns the time until the next scheduled wake-up. It returns zero
// for unknown, cancelled, or already-fired one-shot timers, including wake-ups
// still waiting for delivery. Querying a timer does not change its schedule.
func (s *Service) Remaining(id int) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()

	if e, ok := s.timers[id]; ok {
		return max(0, time.Until(e.deadline))
	}
	return 0
}

// Cancel stops a timer and removes it.
func (s *Service) Cancel(id int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if e, ok := s.timers[id]; ok {
		e.timer.Stop()
		delete(s.timers, id)
	}
}

// CancelAll stops all timers and clears the map.
func (s *Service) CancelAll() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, e := range s.timers {
		e.timer.Stop()
	}
	clear(s.timers)
}

func (s *Service) schedule(d, interval time.Duration) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.nextID++
	id := s.nextID

	s.timers[id] = &entry{
		interval: interval,
		deadline: time.Now().Add(d),
		timer:    time.AfterFunc(d, func() { s.fire(id) }),
	}

	return id
}

// fire sends the timer event and reschedules if repeating.
func (s *Service) fire(id int) {
	s.mu.Lock()
	e, ok := s.timers[id]
	if !ok {
		s.mu.Unlock()
		return // Cancelled before firing
	}

	repeating := e.interval > 0

	if repeating {
		// Fixed-interval: reschedule immediately
		e.deadline = time.Now().Add(e.interval)
		e.timer.Reset(e.interval)
	} else {
		// One-shot: clean up
		delete(s.timers, id)
	}
	s.mu.Unlock()

	ev := Event{ID: id}
	if repeating {
		// A repeating tick may be dropped when the consumer is
		// saturated - the next tick carries the same information.
		select {
		case s.events <- ev:
		case <-s.done:
		default:
		}
		return
	}

	// A one-shot fire must not be silently dropped: its callback would
	// never run and nothing would ever retry. Block until the consumer
	// drains the queue; done unblocks us if the consumer is gone.
	select {
	case s.events <- ev:
	case <-s.done:
	}
}
