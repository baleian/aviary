package api

import (
	"net/http"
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
	scope := store.StatsScope{
		Caller: personOf(r.Context()), Mine: mine && a.signingIn(), AllAnswers: a.everything(r.Context()),
	}
	if (scope.Mine || !scope.AllAnswers) && scope.Caller.IsZero() {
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
	rows, err := a.store.SessionStats(r.Context(), ids, scope)
	if err != nil {
		return err
	}
	stats := v1.SessionStats{
		ObservedAt: time.Now().UTC(), Since: scope.Since, Until: scope.Until,
		Agents: make([]v1.AgentSessionCounts, len(rows)),
	}
	if len(rows) > 0 {
		stats.ObservedAt = rows[0].ObservedAt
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
	for i, row := range rows {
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
	if !row.LastActiveAt.IsZero() && (counts.LastActiveAt == nil || row.LastActiveAt.After(*counts.LastActiveAt)) {
		counts.LastActiveAt = &row.LastActiveAt
	}
	if p := counts.Period; p != nil {
		p.EndedSessions += row.EndedSessions
		p.Requests += row.Requests
		p.DistinctSessions += row.DistinctSessions
		p.FailedRequests += row.FailedRequests
		p.WaitingRequests += row.WaitingRequests
		p.ReportedRequests += row.Reported
		if row.Reported > 0 {
			if p.Usage == nil {
				p.Usage = &v1.Usage{}
			}
			p.Usage.TotalTokens += row.Tokens
			p.Usage.InputTokens += row.Inputs
			p.Usage.OutputTokens += row.Outputs
		}
	}
}
