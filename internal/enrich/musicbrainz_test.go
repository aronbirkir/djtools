package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
)

// recordingFixture has the shape of a live recording search response, as seen
// on 2026-11-30: each recording carries exactly the keys in mbLiveKeys, and so
// neither genres nor tags. The values are made up. What sits inside releases
// was not recorded and is not read, so it is left empty here.
const recordingFixture = `{"recordings":[
 {"id":"00000000-0000-4000-8000-000000000001","score":100,"artist-credit-id":"00000000-0000-4000-8000-0000000000a1",
  "title":"Test Track","length":245000,"video":null,"disambiguation":"",
  "artist-credit":[{"name":"Test Artist","joinphrase":" feat. "},{"name":"Guest"}],
  "first-release-date":"2015-03-02","releases":[]},
 {"id":"00000000-0000-4000-8000-000000000002","score":87,"artist-credit-id":"00000000-0000-4000-8000-0000000000a2",
  "title":"Test Track (Live)","length":301000,"video":null,"disambiguation":"live",
  "artist-credit":[{"name":"Test Artist"}],
  "first-release-date":"","releases":[]}
]}`

// mbLiveKeys are the keys a recording had in the live response: what the
// service sent, written out here, not a copy of what mbRecording reads.
var mbLiveKeys = []string{"artist-credit", "artist-credit-id", "disambiguation", "first-release-date",
	"id", "length", "releases", "score", "title", "video"}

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
	// The live search gives a title, the credited artists and a date: no
	// genres, no styles, no label.
	want := []Candidate{
		{Source: SourceMusicBrainz, Artist: "Test Artist feat. Guest", Title: "Test Track", Year: 2015},
		{Source: SourceMusicBrainz, Artist: "Test Artist", Title: "Test Track (Live)"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("candidates =\n%+v\nwant\n%+v", got, want)
	}
	if m.Name() != SourceMusicBrainz {
		t.Errorf("Name() = %q, want %q", m.Name(), SourceMusicBrainz)
	}
}

// The fixture must stay in the shape that was seen, or the test above pins
// something the service does not send.
func TestTheRecordingFixtureHasTheLiveShape(t *testing.T) {
	var r struct {
		Recordings []map[string]json.RawMessage `json:"recordings"`
	}
	if err := json.Unmarshal([]byte(recordingFixture), &r); err != nil || len(r.Recordings) == 0 {
		t.Fatalf("the fixture does not parse: %v", err)
	}
	for i, rec := range r.Recordings {
		var keys []string
		for key := range rec {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if !reflect.DeepEqual(keys, mbLiveKeys) {
			t.Errorf("recording %d has the keys %v, want %v", i, keys, mbLiveKeys)
		}
	}
}

// So from a live response MusicBrainz can add a year and nothing else.
func TestMusicBrainzSuppliesOnlyTheYear(t *testing.T) {
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(recordingFixture)) })
	p := buildOne(t, Fields{}, m)
	if len(p.Entries) != 1 || p.Entries[0].New != (Fields{Year: "2015"}) || p.Entries[0].Source != SourceMusicBrainz {
		t.Errorf("entries %+v, skipped %v; want only the year proposed, from %s", p.Entries, p.Skipped, SourceMusicBrainz)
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
	want := fmt.Sprintf(mbQueryFormat,
		mbFieldRecording, `say \"hi\"\: part \(one\)`,
		mbFieldArtist, `ac\/dc \+ friends\\foes`)
	if got != want {
		t.Errorf("luceneQuery =\n%s\nwant\n%s", got, want)
	}

	// Whatever the text, the two groups must stay closed: every character of
	// the query syntax inside them is escaped, and unescaping gives the words
	// back, in lower case.
	for _, text := range []string{`"`, `\`, `\"`, `a" OR artist:"b`, `x\`, `a) OR artist:(b`, luceneSpecial, "plain words"} {
		got := luceneQuery(Query{Artist: text, Title: text})
		prefix := mbFieldRecording + ":("
		middle := ") AND " + mbFieldArtist + ":("
		rest, ok := strings.CutPrefix(got, prefix)
		if !ok || !strings.HasSuffix(rest, ")") {
			t.Errorf("text %q: query %s has lost its shape", text, got)
			continue
		}
		rest = strings.TrimSuffix(rest, ")")
		half := (len(rest) - len(middle)) / 2
		if half < 0 || rest[half:half+len(middle)] != middle || rest[:half] != rest[half+len(middle):] {
			t.Errorf("text %q: query %s has lost its shape", text, got)
			continue
		}
		escaped := rest[:half]
		if want := strings.Join(strings.Fields(strings.ToLower(text)), " "); unescape(escaped) != want {
			t.Errorf("text %q: escaped as %s, which reads back as %q, want %q", text, escaped, unescape(escaped), want)
		}
		backslashes := 0
		for _, r := range escaped {
			if strings.ContainsRune(luceneSpecial, r) && r != '\\' && backslashes%2 == 0 {
				t.Errorf("text %q: %q is not escaped in %s", text, r, escaped)
			}
			if r == '\\' {
				backslashes++
			} else {
				backslashes = 0
			}
		}
	}
}

// The characters and operators the Lucene query syntax documents as special,
// written out: + - && || ! ( ) { } [ ] ^ " ~ * ? : \ /. This list is the
// external syntax, not a copy of luceneSpecial, so a character dropped from
// that constant fails here.
func TestLuceneEscapesEverySpecialCharacterOfTheQuerySyntax(t *testing.T) {
	const text = `a+b-c&&d||e!f(g)h{i}j[k]l^m"n~o*p?q:r\s/t`
	const want = `a\+b\-c\&\&d\|\|e\!f\(g\)h\{i\}j\[k\]l\^m\"n\~o\*p\?q\:r\\s\/t`
	if got := lucene(text); got != want {
		t.Errorf("lucene(%s) =\n%s\nwant\n%s", text, got, want)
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

func TestMusicBrainzReadsTheYearADateStartsWith(t *testing.T) {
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

// mbVotes serves one recording matching testQuery whose votes (the JSON after
// "genres": or "tags":) are as given, and returns the source.
func mbVotes(t *testing.T, votes string) *MusicBrainz {
	t.Helper()
	body := fmt.Sprintf(`{"recordings":[{"title":%q,"artist-credit":[{"name":%q}],%s}]}`, testTitle, testArtist, votes)
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) })
	return m
}

// A broad genre must not replace a generic one just because MusicBrainz lists
// it beside the styles, and with more votes.
func TestMusicBrainzBroadGenreDoesNotStandInForAStyle(t *testing.T) {
	generic := Fields{Genre: GenericGenres[0], Label: "L", Year: "2000"}
	p := buildOne(t, generic, mbVotes(t, `"genres":[{"name":"electronic","count":5},{"name":"deep house","count":3}]`))
	if len(p.Entries) != 1 || p.Entries[0].New.Genre != "Deep House" {
		t.Errorf("entries %+v, skipped %v; want the style Deep House proposed, not the broad genre", p.Entries, p.Skipped)
	}
}

func TestMusicBrainzOnlyABroadGenreProposesNothingForAGenericGenre(t *testing.T) {
	generic := Fields{Genre: GenericGenres[0], Label: "L", Year: "2000"}
	p := buildOne(t, generic, mbVotes(t, `"genres":[{"name":"electronic","count":5}]`))
	if len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonNothingToAdd) {
		t.Errorf("entries %+v, skipped %v; a generic genre must not be replaced by a broad one", p.Entries, p.Skipped)
	}
}

func TestMusicBrainzDropsStylesWithASingleVote(t *testing.T) {
	m := mbVotes(t, `"genres":[{"name":"deep house","count":1},{"name":"tech house"}]`)
	got, err := m.Lookup(context.Background(), testQuery)
	// The entry with no count at all is kept: there is nothing to judge it by.
	if want := []string{"Tech House"}; err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].Styles, want) {
		t.Errorf("got %+v, %v; want only the styles %v", got, err, want)
	}
	if mbMinVotes != 2 {
		t.Errorf("mbMinVotes = %d; the fixture above takes a single vote to be too few and two to be enough", mbMinVotes)
	}

	// The same at the boundary, for genres and for tags, broad names included.
	var broad string
	for name := range mbBroadGenres {
		broad = name
		break
	}
	for _, field := range []string{"genres", "tags"} {
		votes := fmt.Sprintf(`%q:[{"name":"minimal","count":%d},{"name":"deep house","count":%d},{"name":%q,"count":%d},{"name":%q,"count":%d}]`,
			field, mbMinVotes-1, mbMinVotes, broad, mbMinVotes-1, broad+" ", mbMinVotes)
		got, err := mbVotes(t, votes).Lookup(context.Background(), testQuery)
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: got %+v, %v", field, got, err)
		}
		if want := []string{"Deep House"}; !reflect.DeepEqual(got[0].Styles, want) {
			t.Errorf("%s: styles %v, want %v", field, got[0].Styles, want)
		}
		if want := []string{titleWords(broad)}; !reflect.DeepEqual(got[0].Genres, want) {
			t.Errorf("%s: genres %v, want %v", field, got[0].Genres, want)
		}
	}
}

// Every broad name is kept out of the styles, however it is capitalised, and
// what is left keeps its order: most votes first.
func TestMusicBrainzSortsBroadGenresFromStyles(t *testing.T) {
	if !mbBroadGenres["electronic"] {
		t.Fatal("the fixtures in this file take electronic to be a broad genre")
	}
	if mbBroadGenres["house"] || mbBroadGenres["deep house"] {
		t.Error("house and deep house are styles, not broad genres")
	}
	for broad := range mbBroadGenres {
		if broad != strings.ToLower(broad) {
			t.Errorf("%q: names in mbBroadGenres are compared lower-cased and must be lower case", broad)
		}
		votes := fmt.Sprintf(`"genres":[{"name":"tech house","count":3},{"name":%q,"count":9},{"name":"deep house","count":5}]`, strings.ToUpper(broad))
		got, err := mbVotes(t, votes).Lookup(context.Background(), testQuery)
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: got %+v, %v", broad, got, err)
		}
		if want := []string{"Deep House", "Tech House"}; !reflect.DeepEqual(got[0].Styles, want) {
			t.Errorf("%s: styles %v, want %v", broad, got[0].Styles, want)
		}
		if len(got[0].Genres) != 1 || !strings.EqualFold(got[0].Genres[0], broad) {
			t.Errorf("%s: genres %v, want it alone", broad, got[0].Genres)
		}
	}
}

// An empty genre may still take the broad one, as with Discogs.
func TestMusicBrainzBroadGenreFillsAnEmptyGenre(t *testing.T) {
	p := buildOne(t, Fields{Label: "L", Year: "2000"}, mbVotes(t, `"genres":[{"name":"electronic","count":5}]`))
	if len(p.Entries) != 1 || p.Entries[0].New.Genre != "Electronic" {
		t.Errorf("entries %+v, skipped %v; want the broad genre for an empty one", p.Entries, p.Skipped)
	}
}

// The live search carried neither genres nor tags; should a response carry
// tags and no genres, they are read the same way.
func TestMusicBrainzReadsTagsWhenThereAreNoGenres(t *testing.T) {
	for name, votes := range map[string]string{
		"no genres":    `"tags":[{"name":"deep house","count":3}]`,
		"empty genres": `"genres":[],"tags":[{"name":"deep house","count":3}]`,
	} {
		got, err := mbVotes(t, votes).Lookup(context.Background(), testQuery)
		if want := []string{"Deep House"}; err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].Styles, want) {
			t.Errorf("%s: got %+v, %v; want the styles %v", name, got, err, want)
		}
	}
	// Genres, when there are any, are what is read.
	got, err := mbVotes(t, `"genres":[{"name":"techno","count":2}],"tags":[{"name":"deep house","count":3}]`).Lookup(context.Background(), testQuery)
	if want := []string{"Techno"}; err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].Styles, want) {
		t.Errorf("genres and tags: got %+v, %v; want the styles %v", got, err, want)
	}
	// A broad tag is no more a style than a broad genre is.
	generic := Fields{Genre: GenericGenres[0], Label: "L", Year: "2000"}
	p := buildOne(t, generic, mbVotes(t, `"tags":[{"name":"electronic","count":5}]`))
	if len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonNothingToAdd) {
		t.Errorf("entries %+v, skipped %v; a generic genre must not be replaced by a broad tag", p.Entries, p.Skipped)
	}
}

// Control characters in a tag must not reach either service's query.
func TestQueriesCarryNoControlCharacters(t *testing.T) {
	q := Query{Artist: "Test\x00Artist\x07", Title: "Test\tTrack\nTwo\r"}
	var sent []string
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.URL.Query().Get(mbParamQuery))
		w.Write([]byte(noRecordings))
	})
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.URL.Query().Get(paramArtist), r.URL.Query().Get(paramTrack))
		w.Write([]byte(`{"results":[]}`))
	})
	for _, src := range []Source{m, d} {
		if _, err := src.Lookup(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	// One query from MusicBrainz; an artist and a track for each search Discogs
	// makes when it finds nothing.
	if want := 1 + 2*len(discogsSearchTypes); len(sent) != want {
		t.Fatalf("saw %d query values, want %d", len(sent), want)
	}
	for _, text := range sent {
		if strings.IndexFunc(text, unicode.IsControl) >= 0 {
			t.Errorf("sent %q, which carries a control character", text)
		}
		// Each is replaced by a space, so the words stay apart.
		if strings.Contains(text, "TestArtist") || strings.Contains(text, "TestTrack") || strings.Contains(text, "TrackTwo") {
			t.Errorf("sent %q; a control character was deleted, joining two words", text)
		}
	}
}

// Ordinary text is sent as it is; only its length is capped, in runes.
func TestQueryTextIsCappedAndLeavesOrdinaryTextAlone(t *testing.T) {
	for _, text := range []string{testArtist, testTitle, "Björk", "Track (Original Mix)", "A feat. B", "  padded  ", "!!!", ""} {
		if got := queryText(text); got != text {
			t.Errorf("queryText(%q) = %q; ordinary text must pass unchanged", text, got)
		}
	}
	long := strings.Repeat("é", maxQueryRunes+5)
	want := strings.Repeat("é", maxQueryRunes)
	if got := queryText(long); got != want {
		t.Errorf("queryText cut %d runes to %d, want %d", maxQueryRunes+5, len([]rune(got)), maxQueryRunes)
	}

	q := Query{Artist: long, Title: strings.Repeat("t", maxQueryRunes+1)}
	var sent url.Values
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		sent = r.URL.Query()
		w.Write([]byte(`{"results":[]}`))
	})
	if _, err := d.Lookup(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if sent.Get(paramArtist) != want || len(sent.Get(paramTrack)) != maxQueryRunes {
		t.Errorf("Discogs was sent an artist of %d runes and a title of %d; want %d each",
			len([]rune(sent.Get(paramArtist))), len(sent.Get(paramTrack)), maxQueryRunes)
	}
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		sent = r.URL.Query()
		w.Write([]byte(noRecordings))
	})
	if _, err := m.Lookup(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if got, cut := sent.Get(mbParamQuery), luceneQuery(Query{Artist: queryText(q.Artist), Title: queryText(q.Title)}); got != cut || strings.Contains(got, long) {
		t.Errorf("MusicBrainz was sent a query of %d bytes; want the capped one of %d", len(got), len(cut))
	}
	// The cache key is made from the query as given.
	if cacheKey(m, q) == cacheKey(m, Query{Artist: queryText(q.Artist), Title: queryText(q.Title)}) {
		t.Error("the cache key was made from the capped text")
	}
}

// A tag of nothing but control characters is nothing to search for.
func TestNoRequestForAQueryOfOnlyControlCharacters(t *testing.T) {
	calls := 0
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { calls++ })
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) { calls++ })
	for _, src := range []Source{m, d} {
		for _, q := range []Query{{Artist: "\x00\t", Title: testTitle}, {Artist: testArtist, Title: "\n\x00"}} {
			if got, err := src.Lookup(context.Background(), q); got != nil || err != nil {
				t.Errorf("%s, %q: got %v, %v; want a no-match", src.Name(), q, got, err)
			}
		}
	}
	if calls != 0 {
		t.Errorf("sent %d requests for queries with nothing to search for", calls)
	}
}

// The clock is injected, so the upper bound is tested without the real one.
func TestMusicBrainzYearMustBeInRange(t *testing.T) {
	now := time.Date(2020, time.June, 1, 0, 0, 0, 0, time.UTC)
	latest := now.Year() + mbYearsAhead
	for year, want := range map[int]int{
		mbMinYear - 1: 0,
		mbMinYear:     mbMinYear,
		now.Year():    now.Year(),
		latest:        latest,
		latest + 1:    0,
	} {
		body := fmt.Sprintf(`{"recordings":[{"title":"T","artist-credit":[{"name":"A"}],"first-release-date":"%d-01-01"}]}`, year)
		m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) })
		m.Now = func() time.Time { return now }
		got, err := m.Lookup(context.Background(), testQuery)
		if err != nil || len(got) != 1 || got[0].Year != want {
			t.Errorf("year %d: got %+v, %v; want year %d", year, got, err, want)
		}
	}
}

func TestMusicBrainzYearNeedsFourDigits(t *testing.T) {
	for _, date := range []string{"-123", "+201", "0999", "-2015", "20155", "2 15", "２０１５"} {
		body := fmt.Sprintf(`{"recordings":[{"title":"T","artist-credit":[{"name":"A"}],"first-release-date":%q}]}`, date)
		m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) })
		got, err := m.Lookup(context.Background(), testQuery)
		if err != nil || len(got) != 1 || got[0].Year != 0 {
			t.Errorf("date %q: got %+v, %v; want no year", date, got, err)
		}
	}
}

// MusicBrainz documents the form "name/version ( contact )".
func TestUserAgentHasTheFormMusicBrainzAsksFor(t *testing.T) {
	if !regexp.MustCompile(`^[^\s/]+/[^\s/]+ \( https://\S+ \)$`).MatchString(UserAgent) {
		t.Errorf("UserAgent = %q; want name/version ( contact-url )", UserAgent)
	}
}

// MusicBrainz is optional help: a request it is slow to answer is given up on
// sooner than one to Discogs, the source the run depends on.
func TestMusicBrainzGivesUpOnASlowRequestSoonerThanDiscogs(t *testing.T) {
	mb, discogs := NewMusicBrainz("").Client.Timeout, NewDiscogs(testToken, "").Client.Timeout
	if mb != mbTimeout || discogs != discogsTimeout {
		t.Errorf("timeouts %v and %v; want mbTimeout (%v) and discogsTimeout (%v)", mb, discogs, mbTimeout, discogsTimeout)
	}
	if mbTimeout <= 0 || mbTimeout >= discogsTimeout {
		t.Errorf("mbTimeout = %v; want a real limit shorter than Discogs's %v", mbTimeout, discogsTimeout)
	}
}

// testTimeout stands in for mbTimeout in tests: the only real time they spend.
const testTimeout = 5 * time.Millisecond

// newHangingMB is a MusicBrainz whose server never answers: each request is
// held until the client gives up on it, which it does after testTimeout.
//
// The count of requests is atomic: the client gives up on a request without
// waiting for its handler, so nothing else orders the handler's write before
// the test's read.
func newHangingMB(t *testing.T) (*MusicBrainz, *atomic.Int32) {
	t.Helper()
	calls := new(atomic.Int32)
	released := make(chan struct{})
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-r.Context().Done():
		case <-released:
		}
	})
	// Runs before the server is closed, which waits for its handlers.
	t.Cleanup(func() { close(released) })
	m.Client.Timeout = testTimeout
	return m, calls
}

// A request that outlasts the timeout is an ordinary failed lookup: not
// throttling (there is nothing to wait out), and not the run being cancelled.
func TestMusicBrainzRequestTimesOut(t *testing.T) {
	m, calls := newHangingMB(t)
	ctx := context.Background()
	_, err := m.Lookup(ctx, testQuery)
	if err == nil || calls.Load() != 1 {
		t.Fatalf("err = %v after %d requests; want an error after one", err, calls.Load())
	}
	if errors.Is(err, ErrThrottled) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
		t.Errorf("err = %v; a timeout is neither throttling nor a cancelled run", err)
	}
	if !strings.Contains(err.Error(), SourceMusicBrainz) {
		t.Errorf("err = %v; want it to name the source", err)
	}
}

// The query asks for the words of the title and of the artist, not for exact
// phrases, which found nothing for a title the databases spell another way.
func TestLuceneQueryGroupsTheWordsOfEachField(t *testing.T) {
	got := luceneQuery(Query{Artist: "Bee Gees", Title: "Stayin Alive 1977"})
	want := mbFieldRecording + ":(stayin alive 1977) AND " + mbFieldArtist + ":(bee gees)"
	if got != want {
		t.Errorf("luceneQuery =\n%s\nwant\n%s", got, want)
	}
	// AND, OR and NOT are operators only in capitals: as words of a title they
	// are sent in lower case, like every other word.
	got = luceneQuery(Query{Artist: "A", Title: "Me AND You OR NOT"})
	if want := mbFieldRecording + ":(me and you or not) AND " + mbFieldArtist + ":(a)"; got != want {
		t.Errorf("luceneQuery =\n%s\nwant\n%s", got, want)
	}
}

// mbVariants answers a query that is one of known with a recording of q, and
// any other with nothing; it records the queries in order.
func mbVariants(t *testing.T, q Query, title string, known ...string) (*MusicBrainz, *[]string) {
	t.Helper()
	seen := new([]string)
	m, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get(mbParamQuery)
		*seen = append(*seen, query)
		for _, k := range known {
			if query == k {
				fmt.Fprintf(w, `{"recordings":[{"title":%q,"artist-credit":[{"name":%q}],"first-release-date":"1977"}]}`, title, q.Artist)
				return
			}
		}
		w.Write([]byte(noRecordings))
	})
	return m, seen
}

func TestMusicBrainzTriesTheTitleWithoutItsBrackets(t *testing.T) {
	const tagged, stripped = "Stayin Alive 1977 (Disco Purrfection Version)", "Stayin Alive 1977"
	q := Query{Artist: "Bee Gees", Title: tagged}
	first, second := luceneQuery(q), luceneQuery(Query{Artist: q.Artist, Title: stripped})
	if first == second {
		t.Fatal("test is broken: the two variants make one query")
	}

	m, seen := mbVariants(t, q, stripped, second)
	cands, err := m.Lookup(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{first, second}; !reflect.DeepEqual(*seen, want) {
		t.Errorf("queries\n%v\nwant\n%v", *seen, want)
	}
	// What the bare title finds is the original recording: it comes back, and
	// is not the version asked for.
	if match, ok := Rank(q, cands); len(cands) != 1 || !ok || !match.OtherVersion || usable(q, cands) {
		t.Errorf("candidates %+v, match %+v; want the original, marked as another version", cands, match)
	}
	if most := m.Pacing()[0].PerTrack; most != maxArtistVariants*maxTitleVariants || len(*seen) > most {
		t.Errorf("%d requests for one track; Pacing says at most %d, want %d", len(*seen), most, maxArtistVariants*maxTitleVariants)
	}

	// Found as tagged: one request, and it is the version. No brackets: one
	// request.
	m, seen = mbVariants(t, q, tagged, first)
	cands, err = m.Lookup(context.Background(), q)
	if err != nil || len(cands) != 1 || !usable(q, cands) || len(*seen) != 1 {
		t.Errorf("found as tagged: candidates %+v after %d requests, err %v", cands, len(*seen), err)
	}
	bare := Query{Artist: q.Artist, Title: stripped}
	m, seen = mbVariants(t, bare, stripped)
	if _, err := m.Lookup(context.Background(), bare); err != nil || !reflect.DeepEqual(*seen, []string{second}) {
		t.Errorf("no brackets: queries %v, err %v; want only %v", *seen, err, second)
	}
}

// MusicBrainz is asked for the same artist variants as Discogs, in order, each
// with every title variant; the artist as tagged with its credit is not sent.
func TestMusicBrainzTriesTheArtistVariants(t *testing.T) {
	q := Query{Artist: "Macklemore & Ryan Lewis feat. Wanz", Title: "Thrift Shop (Radio Edit)"}
	var all []string
	for _, artist := range artistVariants(q.Artist) {
		for _, title := range titleVariants(q.Title) {
			all = append(all, luceneQuery(Query{Artist: artist, Title: title.Title}))
		}
	}
	if len(all) != maxArtistVariants*maxTitleVariants {
		t.Fatalf("test is broken: %d queries, want every variant", len(all))
	}

	// Found under the artist without the credit: one request.
	m, seen := mbVariants(t, q, q.Title, all[0])
	cands, err := m.Lookup(context.Background(), q)
	if err != nil || !usable(q, cands) || !reflect.DeepEqual(*seen, all[:1]) {
		t.Errorf("found without the credit: candidates %+v, err %v, queries\n%v\nwant\n%v", cands, err, *seen, all[:1])
	}

	// Found nowhere: every variant, in order, and no more than Pacing says.
	m, seen = mbVariants(t, q, q.Title)
	cands, err = m.Lookup(context.Background(), q)
	if err != nil || len(cands) != 0 || !reflect.DeepEqual(*seen, all) {
		t.Errorf("found nowhere: candidates %+v, err %v, queries\n%v\nwant\n%v", cands, err, *seen, all)
	}
	if most := m.Pacing()[0].PerTrack; len(*seen) != most {
		t.Errorf("%d requests; Pacing says at most %d", len(*seen), most)
	}
}

// secretWords are an artist and a title no error text may repeat: they are in
// the request's query string, which a transport error would quote in full.
var secretWords = Query{Artist: "Zyxartist", Title: "Qwvtitle"}

// noLeak fails when the text of a lookup error quotes the request.
func noLeak(t *testing.T, what, text string) {
	t.Helper()
	lower := strings.ToLower(text)
	for _, banned := range []string{secretWords.Artist, secretWords.Title, testToken, "http://", "https://", "?", mbParamQuery + "=", paramArtist + "=", paramTrack + "="} {
		if strings.Contains(lower, strings.ToLower(banned)) {
			t.Errorf("%s: the text carries %q: %s", what, banned, text)
		}
	}
	if strings.ContainsFunc(text, unicode.IsControl) {
		t.Errorf("%s: the text carries a control character: %q", what, text)
	}
}

// A request that fails before any response (nothing listening, a timeout) is
// reported by its source and a short cause. The request's URL, which holds the
// artist and the title, is not part of it.
func TestTransportErrorsNameTheSourceAndTheCauseButNotTheRequest(t *testing.T) {
	// Nothing listens here any more: the connection is refused.
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	d := NewDiscogs(testToken, gone.URL)
	mb := NewMusicBrainz(gone.URL)
	for _, src := range []Source{d, mb} {
		_, err := src.Lookup(context.Background(), secretWords)
		if err == nil {
			t.Fatalf("%s: no error from a server that is gone", src.Name())
		}
		noLeak(t, src.Name(), err.Error())
		if !strings.HasPrefix(err.Error(), src.Name()+": ") || len(err.Error()) <= len(src.Name()+": ") {
			t.Errorf("%s: err = %q; want the source and then a cause", src.Name(), err)
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			t.Errorf("%s: the error still wraps a *url.Error, whose text is the whole request: %v", src.Name(), urlErr)
		}
	}

	// A timeout is said in two words, and is still a deadline's error.
	hanging, _ := newHangingMB(t)
	_, err := hanging.Lookup(context.Background(), secretWords)
	if want := SourceMusicBrainz + ": " + msgTimedOut; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, ErrThrottled) {
		t.Errorf("err = %v; want it to remain a deadline's error and nothing else", err)
	}

	// A cancelled run is still recognised as one.
	ctx, cancel := context.WithCancel(context.Background())
	waiting, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	})
	_, err = waiting.Lookup(ctx, secretWords)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if err != nil {
		noLeak(t, "cancelled", err.Error())
	}
}

// The same holds where the error is printed: the failed-lookup line, the
// progress line and the reason a source is switched off.
func TestLookupFailuresArePrintedWithoutTheRequest(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, "Tag Artist", "Tag Title", Fields{})
	var seen []Progress
	p, err := Build(context.Background(), []Track{{Path: path, Rel: "t.mp3"}}, NewDiscogs(testToken, gone.URL), AllFields(),
		func(pr Progress) { seen = append(seen, pr) })
	if err != nil || len(p.Failed) != 1 || len(seen) != 1 {
		t.Fatalf("err %v, plan %+v, progress %+v", err, p, seen)
	}
	var summary strings.Builder
	if err := Summary(&summary, p); err != nil {
		t.Fatal(err)
	}
	line := progressLine(seen[0])
	t.Logf("as printed:\n%s\n%s", summary.String(), line)
	for what, text := range map[string]string{"summary": summary.String(), "progress": seen[0].Status} {
		for _, banned := range []string{testToken, "http://", "Tag+Artist", "Tag%20Artist", "Tag+Title", paramArtist + "=", paramTrack + "="} {
			if strings.Contains(text, banned) {
				t.Errorf("%s carries %q:\n%s", what, banned, text)
			}
		}
		if !strings.Contains(text, ReasonLookupFailed+": "+SourceDiscogs+": ") {
			t.Errorf("%s does not say which source failed:\n%s", what, text)
		}
	}

	// A later source that keeps timing out is switched off with a reason that
	// says so, and no more.
	hanging, _ := newHangingMB(t)
	chain := &Fallback{Sources: []Source{&fakeSource{name: SourceDiscogs}, hanging}}
	for i := 0; i < maxFallbackFailures; i++ {
		if _, err := chain.Lookup(context.Background(), secretWords); err != nil {
			t.Fatal(err)
		}
	}
	off := chain.SwitchedOff()
	if len(off) != 1 || !strings.HasSuffix(off[0].Reason, SourceMusicBrainz+": "+msgTimedOut) {
		t.Fatalf("switched off %+v; want %s, the reason ending in %q", off, SourceMusicBrainz, msgTimedOut)
	}
	noLeak(t, "switch-off reason", off[0].Reason)
	t.Logf("switch-off reason: %s", off[0].Reason)
}
