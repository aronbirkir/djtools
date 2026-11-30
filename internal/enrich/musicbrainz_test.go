package enrich

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// recordingFixture is the response shape the MusicBrainz documentation
// describes; it has not been compared with a live response.
const recordingFixture = `{"recordings":[
 {"title":"Test Track","artist-credit":[{"name":"Test Artist","joinphrase":" feat. "},{"name":"Guest","joinphrase":""}],
  "first-release-date":"2015-03-02","genres":[{"name":"tech house","count":1},{"name":"deep house","count":4}]},
 {"title":"Test Track (Live)","artist-credit":[{"name":"Test Artist","joinphrase":""}],"first-release-date":""}
]}`

const noRecordings = `{"recordings":[]}`

func newTestMB(t *testing.T, h http.HandlerFunc) (*MusicBrainz, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	m := NewMusicBrainz(srv.URL)
	m.Interval = 0
	return m, recordSleeps(&m.fetcher)
}

func TestMusicBrainzParsesRecordings(t *testing.T) {
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(recordingFixture)) })
	got, err := m.Lookup(context.Background(), testQuery)
	if err != nil {
		t.Fatal(err)
	}
	// Genres come most-voted first, capitalised like Discogs styles.
	want := []Candidate{
		{Source: SourceMusicBrainz, Artist: "Test Artist feat. Guest", Title: "Test Track", Styles: []string{"Deep House", "Tech House"}, Year: 2015},
		{Source: SourceMusicBrainz, Artist: "Test Artist", Title: "Test Track (Live)"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("candidates =\n%+v\nwant\n%+v", got, want)
	}
	if m.Name() != SourceMusicBrainz {
		t.Errorf("Name() = %q, want %q", m.Name(), SourceMusicBrainz)
	}
}

func TestMusicBrainzSendsAUserAgentAndTheQuery(t *testing.T) {
	var gotReq *http.Request
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		gotReq = r
		w.Write([]byte(noRecordings))
	})
	q := Query{Artist: `Test "Artist"`, Title: "Test Track"}
	if _, err := m.Lookup(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if got := gotReq.Header.Get("User-Agent"); got != UserAgent {
		t.Errorf("User-Agent = %q", got)
	}
	if got := gotReq.Header.Get("Authorization"); got != "" {
		t.Errorf("Authorization = %q; MusicBrainz takes no credentials", got)
	}
	if gotReq.URL.Path != recordingPath {
		t.Errorf("path = %q, want %q", gotReq.URL.Path, recordingPath)
	}
	for param, want := range map[string]string{
		mbParamQuery:  luceneQuery(q),
		mbParamFormat: mbFormatJSON,
		mbParamLimit:  mbLimit,
	} {
		if got := gotReq.URL.Query().Get(param); got != want {
			t.Errorf("%s param = %q, want %q", param, got, want)
		}
	}
}

// unescape undoes Lucene's backslash escaping.
func unescape(s string) string {
	var b strings.Builder
	escaped := false
	for _, r := range s {
		if r == '\\' && !escaped {
			escaped = true
			continue
		}
		escaped = false
		b.WriteRune(r)
	}
	return b.String()
}

func TestLuceneQueryEscapesWhatTheQuerySyntaxWouldRead(t *testing.T) {
	q := Query{Artist: `AC/DC + Friends\Foes`, Title: `Say "Hi": Part (One)`}
	got := luceneQuery(q)
	want := fmt.Sprintf(`%s:"%s" AND %s:"%s"`,
		mbFieldRecording, `Say \"Hi\"\: Part \(One\)`,
		mbFieldArtist, `AC\/DC \+ Friends\\Foes`)
	if got != want {
		t.Errorf("luceneQuery =\n%s\nwant\n%s", got, want)
	}

	// Whatever the text, the two phrases must stay closed: the only unescaped
	// quotes are the four that delimit them, and unescaping gives the text back.
	for _, text := range []string{`"`, `\`, `\"`, `a" OR artist:"b`, `x\`, luceneSpecial, "plain words"} {
		got := luceneQuery(Query{Artist: text, Title: text})
		prefix := mbFieldRecording + `:"`
		middle := `" AND ` + mbFieldArtist + `:"`
		rest, ok := strings.CutPrefix(got, prefix)
		if !ok || !strings.HasSuffix(rest, `"`) {
			t.Errorf("text %q: query %s has lost its shape", text, got)
			continue
		}
		rest = strings.TrimSuffix(rest, `"`)
		half := (len(rest) - len(middle)) / 2
		if half < 0 || rest[half:half+len(middle)] != middle || rest[:half] != rest[half+len(middle):] {
			t.Errorf("text %q: query %s has lost its shape", text, got)
			continue
		}
		escaped := rest[:half]
		if unescape(escaped) != text {
			t.Errorf("text %q: escaped as %s, which reads back as %q", text, escaped, unescape(escaped))
		}
		for i, r := range escaped {
			if strings.ContainsRune(luceneSpecial, r) && r != '\\' && (i == 0 || escaped[i-1] != '\\') {
				t.Errorf("text %q: %q is not escaped in %s", text, r, escaped)
			}
		}
	}
}

func TestMusicBrainzRetriesAfter503(t *testing.T) {
	calls := 0
	m, slept := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(noRecordings))
	})
	if _, err := m.Lookup(context.Background(), testQuery); err != nil {
		t.Fatal(err)
	}
	if want := []time.Duration{m.RetryWait}; m.RetryWait <= 0 || !reflect.DeepEqual(*slept, want) {
		t.Errorf("slept %v, want %v", *slept, want)
	}
}

func TestMusicBrainzPacesRequests(t *testing.T) {
	m, slept := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(noRecordings)) })
	if got := NewMusicBrainz("").Interval; got != mbInterval || got < time.Second {
		t.Errorf("default interval = %v; want %v, and no more than one request a second", got, mbInterval)
	}
	m.Interval = mbInterval
	m.Now = func() time.Time { return time.Unix(1000, 0) }
	for i := 0; i < 2; i++ {
		if _, err := m.Lookup(context.Background(), testQuery); err != nil {
			t.Fatal(err)
		}
	}
	if want := []time.Duration{mbInterval}; !reflect.DeepEqual(*slept, want) {
		t.Errorf("slept %v, want %v (only the second request waits)", *slept, want)
	}
}

func TestMusicBrainzServerErrorIsAnErrorThatQuotesTheBody(t *testing.T) {
	const reason = "Invalid query syntax"
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"` + reason + `"}`))
	})
	_, err := m.Lookup(context.Background(), testQuery)
	if err == nil || !strings.Contains(err.Error(), reason) || !strings.Contains(err.Error(), SourceMusicBrainz) {
		t.Errorf("err = %v; want it to name the source and quote %q", err, reason)
	}
	if errors.Is(err, ErrUnauthorized) {
		t.Errorf("err = %v; a bad request is not a credentials problem", err)
	}
}

func TestMusicBrainzStopsOnCancelledContext(t *testing.T) {
	calls := 0
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { calls++ })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Lookup(ctx, testQuery); !errors.Is(err, context.Canceled) || calls != 0 {
		t.Errorf("err = %v after %d requests; want context.Canceled and none", err, calls)
	}
}

func TestMusicBrainzResponseWithoutRecordingsIsAnError(t *testing.T) {
	for _, body := range []string{`{}`, `{"error":"x"}`, `{"recordings":null}`, `not json`} {
		m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) })
		if got, err := m.Lookup(context.Background(), testQuery); err == nil {
			t.Errorf("body %s: got %v with no error; a response without recordings must not look like a no-match", body, got)
		}
	}
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(noRecordings)) })
	if got, err := m.Lookup(context.Background(), testQuery); err != nil || got != nil {
		t.Errorf("an empty recordings array is a valid no-match; got %v, %v", got, err)
	}
}

func TestMusicBrainzSkipsLookupsWithoutArtistOrTitle(t *testing.T) {
	calls := 0
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte(recordingFixture))
	})
	for _, q := range []Query{{Artist: "", Title: "T"}, {Artist: "A", Title: ""}, {Artist: " \t", Title: "T"}, {Artist: "A", Title: "  "}} {
		if got, err := m.Lookup(context.Background(), q); got != nil || err != nil {
			t.Errorf("Lookup(%+v) = %v, %v; want nil, nil", q, got, err)
		}
	}
	if calls != 0 {
		t.Errorf("sent %d requests for queries with nothing to search for", calls)
	}
}

func TestMusicBrainzReadsOnlyAPlausibleYear(t *testing.T) {
	for date, want := range map[string]int{"2015-03-02": 2015, "1999": 1999, "": 0, "199": 0, "abcd-01": 0, "0000": 0} {
		body := fmt.Sprintf(`{"recordings":[{"title":"T","artist-credit":[{"name":"A"}],"first-release-date":%q}]}`, date)
		m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) })
		got, err := m.Lookup(context.Background(), testQuery)
		if err != nil || len(got) != 1 || got[0].Year != want {
			t.Errorf("date %q: got %+v, %v; want year %d", date, got, err, want)
		}
	}
}

// MusicBrainz reports the track title, so unlike a Discogs candidate one of
// its candidates is scored on the title as well as the artist.
func TestMusicBrainzCandidatesAreScoredOnTheTitleToo(t *testing.T) {
	recording := func(title string, year int) string {
		return fmt.Sprintf(`{"title":%q,"artist-credit":[{"name":%q}],"first-release-date":"%d"}`, title, testArtist, year)
	}
	lookup := func(recordings ...string) []Candidate {
		t.Helper()
		body := `{"recordings":[` + strings.Join(recordings, ",") + `]}`
		m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) })
		cands, err := m.Lookup(context.Background(), testQuery)
		if err != nil {
			t.Fatal(err)
		}
		return cands
	}

	// The right artist with another title comes first and is older, which
	// would win on the artist alone.
	m, ok := Rank(testQuery, lookup(recording("Some Other Song", 1990), recording(testTitle, 2015)))
	if !ok || m.Candidate.Title != testTitle || m.Band != BandStrong {
		t.Errorf("best = %+v (found %v); want the recording titled %q, strong", m, ok, testTitle)
	}
	// On its own, the right artist's other song is not a match.
	m, ok = Rank(testQuery, lookup(recording("Some Other Song", 1990)))
	if !ok || m.Band != BandWeak {
		t.Errorf("best = %+v (found %v); want a weak match for another title by the same artist", m, ok)
	}
}

func TestMusicBrainzGivesUpWithErrThrottledWhenAlwaysUnavailable(t *testing.T) {
	calls := 0
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	_, err := m.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
	if !errors.Is(err, ErrThrottled) {
		t.Errorf("err = %v, want ErrThrottled", err)
	}
	if calls != maxRetries+1 {
		t.Errorf("calls = %d, want %d", calls, maxRetries+1)
	}
}

// MusicBrainz answers 503 when it is busy, sporadically: a flat short wait
// spends every retry inside the same busy spell.
func TestMusicBrainzWaitsLongerBeforeEachRetry(t *testing.T) {
	m, slept := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	if _, err := m.Lookup(context.Background(), testQuery); !errors.Is(err, ErrThrottled) {
		t.Fatalf("err = %v, want ErrThrottled", err)
	}
	if len(*slept) != maxRetries {
		t.Fatalf("slept %v, want %d waits", *slept, maxRetries)
	}
	for i := 1; i < len(*slept); i++ {
		if (*slept)[i] <= (*slept)[i-1] {
			t.Errorf("slept %v; want each wait longer than the one before", *slept)
			break
		}
	}
	var want []time.Duration
	for wait, i := mbRetryWait, 0; i < maxRetries; wait, i = wait*mbRetryFactor, i+1 {
		want = append(want, wait)
	}
	if !reflect.DeepEqual(*slept, want) {
		t.Errorf("slept %v, want %v", *slept, want)
	}
}

// What the server asks for still comes first, up to the cap.
func TestMusicBrainzHonoursRetryAfterUpToTheCap(t *testing.T) {
	const asked = 9 * time.Second
	headers := []string{
		strconv.Itoa(int(asked / time.Second)),
		strconv.Itoa(int(maxRetryAfter/time.Second) + 1),
		"", // none: the source's own backoff
	}
	calls := 0
	m, slept := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		if calls < len(headers) {
			if headers[calls] != "" {
				w.Header().Set("Retry-After", headers[calls])
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			calls++
			return
		}
		w.Write([]byte(noRecordings))
	})
	if len(headers) > maxRetries {
		t.Fatalf("the test needs %d retries; only %d are made", len(headers), maxRetries)
	}
	if _, err := m.Lookup(context.Background(), testQuery); err != nil {
		t.Fatal(err)
	}
	// The third wait is the backoff's third step.
	want := []time.Duration{asked, maxRetryAfter, mbRetryWait * mbRetryFactor * mbRetryFactor}
	if !reflect.DeepEqual(*slept, want) {
		t.Errorf("slept %v, want %v", *slept, want)
	}
}
