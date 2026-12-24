package api

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Buckets start by the clocks of the caller, wherever they change, and the
// first starts with the period.
func TestStatsStarts(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ bucket, zone, since, until, want string }{
		{"", "", "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z", ""},
		{"1d", "", "2026-01-01T20:30:00Z", "2026-01-03T00:00:00Z", "2026-01-01T20:30:00Z 2026-01-02T00:00:00Z"},
		{"1d", "Asia/Seoul", "2026-01-01T15:00:00Z", "2026-01-03T15:00:01Z", "2026-01-02T00:00:00+09:00 2026-01-03T00:00:00+09:00 2026-01-04T00:00:00+09:00"},
		// Browsers give some time zones the names that they had before.
		{"1h", "Asia/Calcutta", "2026-01-01T00:10:20.5Z", "2026-01-01T01:40:00Z", "2026-01-01T05:40:20+05:30 2026-01-01T06:00:00+05:30 2026-01-01T07:00:00+05:30"},
		{"1m", "", "2026-01-01T00:00:30Z", "2026-01-01T00:02:30Z", "2026-01-01T00:00:30Z 2026-01-01T00:01:00Z 2026-01-01T00:02:00Z"},
		{"15m", "Asia/Kathmandu", "2026-01-01T00:20:00Z", "2026-01-01T00:50:00Z", "2026-01-01T06:05:00+05:45 2026-01-01T06:15:00+05:45 2026-01-01T06:30:00+05:45"},
		// The first of January was a Thursday.
		{"1w", "", "2026-01-01T00:00:00Z", "2026-01-13T00:00:00Z", "2026-01-01T00:00:00Z 2026-01-05T00:00:00Z 2026-01-12T00:00:00Z"},
		{"1w", "", "2026-01-05T00:00:00Z", "2026-01-12T00:00:01Z", "2026-01-05T00:00:00Z 2026-01-12T00:00:00Z"},
		// One day has 23 hours, and one hour comes twice.
		{"1d", "America/New_York", "2026-03-07T05:00:00Z", "2026-03-10T00:00:00Z", "2026-03-07T00:00:00-05:00 2026-03-08T00:00:00-05:00 2026-03-09T00:00:00-04:00"},
		{"1h", "America/New_York", "2026-11-01T05:00:00Z", "2026-11-01T08:00:00Z", "2026-11-01T01:00:00-04:00 2026-11-01T01:00:00-05:00 2026-11-01T02:00:00-05:00"},
		// One day has no midnight.
		{"1d", "America/Santiago", "2026-09-05T04:00:00Z", "2026-09-08T00:00:00Z", "2026-09-05T00:00:00-04:00 2026-09-06T01:00:00-03:00 2026-09-07T00:00:00-03:00"},
		{"1w", "America/Santiago", "2026-09-04T04:00:00Z", "2026-09-08T00:00:00Z", "2026-09-04T00:00:00-04:00 2026-09-07T00:00:00-03:00"},
		{"day", "", "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z", "bucket must be 1m, 15m, 1h, 1d or 1w"},
		{"1d", "Asia/Nowhere", "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z", "time_zone must be the name of a time zone, such as Asia/Seoul"},
		{"1d", "", "", "", "bucket requires since"},
		{"1h", "", "2026-01-01T00:00:00Z", "2026-02-12T00:00:00Z", "the period has more than 1000 buckets"},
	} {
		query := url.Values{"bucket": {test.bucket}, "time_zone": {test.zone}}
		var since, until *time.Time
		if test.since != "" {
			from, _ := time.Parse(time.RFC3339, test.since)
			to, _ := time.Parse(time.RFC3339, test.until)
			since, until = &from, &to
		}
		starts, err := statsStarts(httptest.NewRequest("GET", "/?"+query.Encode(), nil), since, until)
		var got []string
		for _, start := range starts {
			got = append(got, start.Format(time.RFC3339))
		}
		if err != nil {
			got = []string{err.Error()}
		}
		if told := strings.Join(got, " "); told != test.want {
			t.Errorf("%s in %s from %s: %s\nwant %s", test.bucket, test.zone, test.since, told, test.want)
		}
	}
}
