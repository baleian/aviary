// Package metrics defines the Supervisor's Prometheus metrics.
package metrics

import (
	"net/http"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"aviary/supervisor/internal/store"
)

// Metrics counts and times the turns. Each Supervisor reports only its own
// work, so that the metrics of all replicas add up. State that exists only in
// the database, such as the number of queued turns, is left to State, since
// every replica would report the same value.
type Metrics struct {
	registry *prometheus.Registry
	queue    prometheus.Histogram
	followed *prometheus.GaugeVec
	ended    *prometheus.CounterVec
	waited   *prometheus.HistogramVec
	startup  *prometheus.HistogramVec
	ran      *prometheus.HistogramVec
	events   *prometheus.HistogramVec
	bytes    *prometheus.HistogramVec
	tokens   *prometheus.CounterVec
	refused  *prometheus.CounterVec
	approved *prometheus.HistogramVec
	crashed  *prometheus.CounterVec
	open     prometheus.Gauge
	busy     prometheus.Counter
}

// Reasons for Refused.
const (
	StorageFull        = "storage_full"
	StorageRate        = "storage_rate"
	QueueFull          = "queue_full"
	SenderQueueFull    = "sender_queue_full"
	DelegationLimit    = "delegation_limit"
	DelegationDeadlock = "delegation_deadlock"
)

var (
	refusals = []string{QueueFull, SenderQueueFull, DelegationLimit, DelegationDeadlock, StorageFull, StorageRate}
	// The states in which a turn that ran can end.
	ranStates  = []string{store.TurnCompleted, store.TurnFailed, store.TurnCancelled}
	tokenKinds = []string{"input", "output", "thought", "cached_read", "cached_write"}
	// The option kinds of the Agent Client Protocol, and the other recorded
	// outcomes.
	approvalOutcomes = []string{"allow_once", "allow_always", "reject_once", "reject_always", "cancelled", "other"}
)

// New returns the metrics with every series of the harnesses at zero. A
// series that appears with its first event would not count that event in
// rate() or increase().
func New(harnesses []string) *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		queue: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "aviary_turn_queue_length",
			Help:    "Number of queued turns when a turn is accepted, including that turn.",
			Buckets: []float64{0, 1, 2, 5, 10, 20, 50, 100, 200, 500, 1000},
		}),
		followed: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "aviary_turns_followed",
			Help: "Number of turns that this Supervisor follows.",
		}, []string{"harness"}),
		ended: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "aviary_turns_ended_total",
			Help: "Number of turns that have ended, by state and, for failed turns, reason.",
		}, []string{"harness", "state", "reason"}),
		waited: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "aviary_turn_queue_duration_seconds",
			Help:    "Time that a turn waited in the queue, from its message or from the end of the turns before it in its session until dispatch, in seconds.",
			Buckets: []float64{0.1, 0.5, 1, 2, 5, 10, 30, 60, 120, 300, 600, 1200, 1800, 3600},
		}, []string{"harness"}),
		startup: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "aviary_turn_startup_duration_seconds",
			Help:    "Time from a turn's dispatch until its harness was ready for the message, in seconds.",
			Buckets: []float64{0.5, 1, 2, 3, 5, 10, 20, 30, 60, 90, 120},
		}, []string{"harness"}),
		ran: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "aviary_turn_run_duration_seconds",
			Help:    "Time from a turn's harness being ready for the message until the turn ended, in seconds.",
			Buckets: []float64{1, 2, 5, 10, 30, 60, 120, 300, 600, 1800, 3600, 7200, 14400, 43200, 86400},
		}, []string{"harness", "state"}),
		events: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "aviary_turn_recorded_events",
			Help:    "Runner events through the final checkpoint of each turn with recorded events, including hidden reports.",
			Buckets: prometheus.ExponentialBuckets(1, 4, 11),
		}, []string{"harness", "state"}),
		bytes: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "aviary_turn_generated_bytes",
			Help:    "Bytes in Runner event names and serialized JSON through the final checkpoint of each turn with recorded events.",
			Buckets: prometheus.ExponentialBuckets(256, 4, 12),
		}, []string{"harness", "state"}),
		tokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "aviary_turn_tokens_total",
			Help: "Number of tokens used by turns, as reported by their harnesses. Not a measurement: harnesses differ in what they count.",
		}, []string{"harness", "kind"}),
		refused: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "aviary_messages_refused_total",
			Help: "Number of messages that were not accepted as turns, by reason.",
		}, []string{"reason"}),
		approved: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "aviary_approval_wait_seconds",
			Help:    "Time that a turn waited for a person to answer the approval requests of its harness, in seconds. outcome is the kind of the option selected for the request that the wait ended with, cancelled if the request was cancelled before anyone answered, or other for a kind that the Agent Client Protocol does not define.",
			Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 600, 1200, 1800, 3600},
		}, []string{"harness", "outcome"}),
		crashed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "aviary_sandboxes_crashed_total",
			Help: "Number of crashed sandboxes that went back to their last snapshot, by reason: out_of_memory, or other.",
		}, []string{"reason"}),
		open: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "aviary_open_connections",
			Help: "Number of event streams, terminals, file transfers, calls waiting for their task and requests waiting for a sandbox that this Supervisor holds open.",
		}),
		busy: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "aviary_requests_refused_total",
			Help: "Number of requests that this Supervisor refused with request_busy.",
		}),
	}
	m.registry.MustRegister(
		m.queue, m.followed, m.ended, m.waited, m.startup, m.ran, m.events, m.bytes, m.tokens, m.refused, m.approved, m.crashed, m.open, m.busy,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	for _, reason := range refusals {
		m.refused.WithLabelValues(reason)
	}
	for _, reason := range []string{store.FailureOutOfMemory, otherCrash} {
		m.crashed.WithLabelValues(reason)
	}
	for _, harness := range harnesses {
		m.followed.WithLabelValues(harness)
		m.waited.WithLabelValues(harness)
		m.startup.WithLabelValues(harness)
		for _, state := range []string{store.TurnCompleted, store.TurnCancelled, store.TurnExpired} {
			m.ended.WithLabelValues(harness, state, "")
		}
		for _, reason := range store.FailureReasons {
			m.ended.WithLabelValues(harness, store.TurnFailed, reason)
		}
		for _, state := range ranStates {
			m.ran.WithLabelValues(harness, state)
			m.events.WithLabelValues(harness, state)
			m.bytes.WithLabelValues(harness, state)
		}
		for _, kind := range tokenKinds {
			m.tokens.WithLabelValues(harness, kind)
		}
		for _, outcome := range approvalOutcomes {
			m.approved.WithLabelValues(harness, outcome)
		}
	}
	return m
}

// Handler serves the metrics.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Accepted records an accepted turn and the number of queued turns, including
// it.
func (m *Metrics) Accepted(queued int) {
	m.queue.Observe(float64(queued))
}

const otherCrash = "other"

// Crashed counts a crashed sandbox that went back to its last snapshot.
func (m *Metrics) Crashed(outOfMemory bool) {
	reason := otherCrash
	if outOfMemory {
		reason = store.FailureOutOfMemory
	}
	m.crashed.WithLabelValues(reason).Inc()
}

// Following counts a turn that this Supervisor follows, until the returned
// function is called.
func (m *Metrics) Following(harness string) (left func()) {
	followed := m.followed.WithLabelValues(harness)
	followed.Inc()
	return followed.Dec
}

// Dispatched records how long a dispatched turn was queued.
func (m *Metrics) Dispatched(harness string, waited time.Duration) {
	m.waited.WithLabelValues(harness).Observe(waited.Seconds())
}

// Started records how long a turn took from dispatch until its harness was
// ready for the message.
func (m *Metrics) Started(harness string, startup time.Duration) {
	m.startup.WithLabelValues(harness).Observe(startup.Seconds())
}

// Ended records how a turn of the harness ended.
func (m *Metrics) Ended(harness string, turn store.Turn) {
	var reason string
	if turn.Failure != nil {
		reason = turn.Failure.Reason
	}
	m.ended.WithLabelValues(harness, turn.State, reason).Inc()
	if turn.StartedAt != nil && turn.EndedAt != nil {
		m.ran.WithLabelValues(harness, turn.State).Observe(turn.EndedAt.Sub(*turn.StartedAt).Seconds())
	}
	if turn.RecordedSeq > 0 {
		m.events.WithLabelValues(harness, turn.State).Observe(float64(turn.RecordedSeq))
		m.bytes.WithLabelValues(harness, turn.State).Observe(float64(turn.GeneratedBytes))
	}
	if usage := turn.Usage; usage != nil {
		m.tokens.WithLabelValues(harness, "input").Add(float64(usage.InputTokens))
		m.tokens.WithLabelValues(harness, "output").Add(float64(usage.OutputTokens))
		for kind, tokens := range map[string]*int64{
			"thought": usage.ThoughtTokens, "cached_read": usage.CachedReadTokens, "cached_write": usage.CachedWriteTokens,
		} {
			if tokens != nil {
				m.tokens.WithLabelValues(harness, kind).Add(float64(*tokens))
			}
		}
	}
}

// Approved records how long a turn waited for a person to answer the
// approval requests of its harness. The outcome is the kind of the option
// chosen for the request that the wait ended with, or "cancelled". Kinds
// other than those of the Agent Client Protocol are recorded as "other",
// since the runner is not trusted.
func (m *Metrics) Approved(harness, outcome string, waited time.Duration) {
	if !slices.Contains(approvalOutcomes, outcome) {
		outcome = "other"
	}
	m.approved.WithLabelValues(harness, outcome).Observe(waited.Seconds())
}

// Opened counts a connection that stays open, until the returned function is
// called.
func (m *Metrics) Opened() (closed func()) {
	m.open.Inc()
	return m.open.Dec
}

// DatabaseWait tells how long uses of the database have waited for a
// connection, in all.
func (m *Metrics) DatabaseWait(waited func() time.Duration) {
	m.registry.MustRegister(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "aviary_database_wait_seconds_total",
		Help: "Time for which requests and the work of this Supervisor have waited for a connection to the database.",
	}, func() float64 { return waited().Seconds() }))
}

// Busy counts a request that found no place.
func (m *Metrics) Busy() {
	m.busy.Inc()
}

// Refused records that a message was not accepted as a turn.
func (m *Metrics) Refused(reason string) {
	m.refused.WithLabelValues(reason).Inc()
}
