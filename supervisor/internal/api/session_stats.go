package api

import (
	"net/http"
	"strconv"
	"time"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
)

// statsScope applies the same ownership and response rules to counts and
// individual session summaries.
func (a *api) statsScope(r *http.Request) (store.StatsScope, error) {
	mine, err := queryBool(r, "mine")
	if err != nil {
		return store.StatsScope{}, err
	}
	scope := store.StatsScope{Caller: personOf(r.Context()), Mine: mine && a.signingIn()}
	if a.signingIn() && scope.Caller.IsZero() {
		return store.StatsScope{}, errNotOwner
	}
	return scope, nil
}

func (a *api) recentSessions(w http.ResponseWriter, r *http.Request) error {
	ids, err := a.sessionAgents(r)
	if err != nil {
		return err
	}
	scope, err := a.statsScope(r)
	if err != nil {
		return err
	}
	limit, err := queryNumber(r, "limit", 20, 20)
	if err != nil {
		return err
	}
	rows, err := a.store.RecentSessions(r.Context(), ids, scope, limit)
	if err != nil {
		return err
	}
	recent := v1.RecentSessions{Sessions: make([]v1.SessionSummary, len(rows))}
	for i, row := range rows {
		recent.Sessions[i] = v1.SessionSummary{
			ID: row.ID.String(), AgentID: row.AgentID.String(), Title: row.Title,
			ActiveAt: row.ActiveAt, Status: row.Status, NeedsResponse: row.NeedsResponse,
		}
	}
	respond(w, http.StatusOK, recent)
	return nil
}

// sessionStats counts open sessions and, when asked, work in a time interval.
func (a *api) sessionStats(w http.ResponseWriter, r *http.Request) error {
	ids, err := a.sessionAgents(r)
	if err != nil {
		return err
	}
	scope, err := a.statsScope(r)
	if err != nil {
		return err
	}
	if scope.Since, err = statsTime(r, "since"); err != nil {
		return err
	}
	if scope.Until, err = statsTime(r, "until"); err != nil {
		return err
	}
	if scope.Until != nil && (scope.Since == nil || !scope.Since.Before(*scope.Until)) {
		return invalid("until requires an earlier since")
	}
	if scope.Starts, err = statsStarts(r, scope.Since, scope.Until); err != nil {
		return err
	}
	counted, err := a.store.SessionStats(r.Context(), ids, scope)
	if err != nil {
		return err
	}
	stats := v1.SessionStats{
		ObservedAt: time.Now().UTC(), Since: scope.Since, Until: scope.Until,
		Agents:  make([]v1.AgentSessionCounts, len(counted.Agents)),
		Buckets: make([]v1.RequestBucket, len(counted.Buckets)),
	}
	if !counted.ObservedAt.IsZero() {
		stats.ObservedAt = counted.ObservedAt
	}
	if stats.Since != nil {
		if stats.Until == nil {
			stats.Until = &stats.ObservedAt
			if !stats.Since.Before(*stats.Until) {
				return invalid("since must precede the observation time")
			}
		}
		stats.Total.Period = &v1.SessionPeriod{}
	}
	for i, asked := range counted.Buckets {
		bucket := &stats.Buckets[i]
		bucket.Start, bucket.Requests = scope.Starts[i], asked.Requests
		bucket.DistinctSessions, bucket.FailedRequests = asked.DistinctSessions, asked.FailedRequests
		bucket.Usage = addUsage(nil, asked)
	}
	for i, row := range counted.Agents {
		agent := &stats.Agents[i]
		agent.AgentID = row.AgentID.String()
		if stats.Since != nil {
			agent.Period = &v1.SessionPeriod{}
		}
		addSessionCounts(&agent.SessionCounts, row)
		addSessionCounts(&stats.Total, row)
	}
	respond(w, http.StatusOK, stats)
	return nil
}

func statsTime(r *http.Request, name string) (*time.Time, error) {
	values := r.URL.Query()[name]
	if len(values) == 0 {
		return nil, nil
	}
	at, err := time.Parse(time.RFC3339Nano, values[0])
	if err != nil || len(values) != 1 {
		return nil, invalid(name + " must be an RFC 3339 timestamp")
	}
	return &at, nil
}

// maxBuckets has room for the hours of a month and the days of two years.
const maxBuckets = 1000

// The buckets that divide an hour, in minutes. The others are days.
var bucketMinutes = map[string]int{"1m": 1, "15m": 15, "1h": 60}

// statsStarts returns when the buckets of the period start, as the request
// asks, or nothing if it does not.
func statsStarts(r *http.Request, since, until *time.Time) ([]time.Time, error) {
	query := r.URL.Query()
	bucket := query.Get("bucket")
	if bucket == "" {
		return nil, nil
	}
	if bucketMinutes[bucket] == 0 && bucket != "1d" && bucket != "1w" {
		return nil, invalid("bucket must be 1m, 15m, 1h, 1d or 1w")
	}
	if since == nil {
		return nil, invalid("bucket requires since")
	}
	zone, err := time.LoadLocation(query.Get("time_zone"))
	if err != nil {
		return nil, invalid("time_zone must be the name of a time zone, such as Asia/Seoul")
	}
	end := time.Now()
	if until != nil {
		end = *until
	}
	starts := []time.Time{since.In(zone)}
	for {
		next := nextStart(starts[len(starts)-1], bucket)
		if !next.Before(end) {
			return starts, nil
		}
		if len(starts) == maxBuckets {
			return nil, invalid("the period has more than " + strconv.Itoa(maxBuckets) + " buckets")
		}
		starts = append(starts, next)
	}
}

// nextStart returns when the next bucket starts by the clocks of the time's
// zone: at a full quarter, for example, at midnight, or at that of a Monday.
func nextStart(at time.Time, bucket string) time.Time {
	if minutes := bucketMinutes[bucket]; minutes > 0 {
		past := time.Duration(at.Minute()%minutes)*time.Minute + time.Duration(at.Second())*time.Second + time.Duration(at.Nanosecond())
		return at.Add(time.Duration(minutes)*time.Minute - past)
	}
	days := 1
	if bucket == "1w" {
		days = 7 - int(at.Weekday()+6)%7
	}
	year, month, day := at.Date()
	next := time.Date(year, month, day+days, 0, 0, 0, 0, at.Location())
	if next.Hour() == 23 {
		// The clocks skip midnight: the day starts as they change.
		_, next = next.ZoneBounds()
	}
	return next
}

// Each session belongs to exactly one agent, so even the distinct session
// counts add up without another query or a second snapshot.
func addSessionCounts(counts *v1.SessionCounts, row store.AgentStats) {
	counts.Open += row.Opened
	counts.Waiting += row.Waiting
	counts.NeedsResponse += row.NeedsResponse
	counts.Running += row.Running
	counts.Queued += row.Queued
	counts.Failed += row.Failed
	counts.Idle += row.Idle
	counts.Background += row.Background
	if !row.LastActiveAt.IsZero() && (counts.LastActiveAt == nil || row.LastActiveAt.After(*counts.LastActiveAt)) {
		counts.LastActiveAt = &row.LastActiveAt
	}
	if p := counts.Period; p != nil {
		p.EndedSessions += row.EndedSessions
		p.Requests += row.Asked.Requests
		p.DistinctSessions += row.Asked.DistinctSessions
		p.FailedRequests += row.Asked.FailedRequests
		p.WaitingRequests += row.Asked.WaitingRequests
		p.ReportedRequests += row.Asked.Reported
		p.Usage = addUsage(p.Usage, row.Asked)
	}
}

// addUsage adds what was used to the sum, which is nil until anything told it.
func addUsage(sum *v1.Usage, asked store.RequestStats) *v1.Usage {
	if !asked.Used {
		return sum
	}
	if sum == nil {
		sum = &v1.Usage{CachedReadTokens: new(int64)}
	}
	sum.TotalTokens += asked.Tokens
	sum.InputTokens += asked.Inputs
	sum.OutputTokens += asked.Outputs
	*sum.CachedReadTokens += asked.Cached
	return sum
}
