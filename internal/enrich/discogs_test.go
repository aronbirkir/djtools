package enrich

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
)

const searchFixture = `{"results":[
 {"title":"Test Artist - Test Release","year":"2015","label":["Test Label"],"genre":["Electronic"],"style":["Deep House","Tech House"]},
 {"title":"Test Artist - Other Release","year":2012,"label":["Not On Label (Test Artist Self-released)"],"genre":["Electronic"],"style":["Techno"]},
 {"title":"no separator here","year":"2001"}
]}`

// liveSearchSample is a live search response of 2026-11-30, trimmed to one
// result and the keys that are read; pagination's contents are left out.
const liveSearchSample = `{"pagination":{},"results":[
 {"title":"Disclosure (3) - Latch","year":"2013","label":["Universal Music"],"genre":["Electronic"],"style":["House","UK Garage"]}
]}`

const testToken = "test-token"

// testMaxYear is the last year parseDiscogs is to believe in tests that are
// not about the year: after every year in the fixtures.
const testMaxYear = 2100

// fixtureQuery is a query searchFixture holds a usable match for, so a lookup
// of it is answered by its first search and makes one request.
var fixtureQuery = Query{Artist: "Test Artist", Title: "Test Track"}

// recordSleeps replaces f's sleep with one that only notes the durations.
func recordSleeps(f *fetcher) *[]time.Duration {
	slept := new([]time.Duration)
	f.Sleep = func(_ context.Context, d time.Duration) error {
		*slept = append(*slept, d)
		return nil
	}
	return slept
}

func newTestDiscogs(t *testing.T, h http.HandlerFunc) (*Discogs, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	d := NewDiscogs(testToken, srv.URL)
	d.Interval = 0
	return d, recordSleeps(&d.fetcher)
}

func TestDiscogsLookupParsesResults(t *testing.T) {
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(searchFixture))
	})
	got, err := d.Lookup(context.Background(), Query{Artist: "Test Artist", Title: "Test Track"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Candidate{
		{Source: SourceDiscogs, Artist: "Test Artist", Release: "Test Release", Genres: []string{"Electronic"}, Styles: []string{"Deep House", "Tech House"}, Label: "Test Label", Year: 2015},
		{Source: SourceDiscogs, Artist: "Test Artist", Release: "Other Release", Genres: []string{"Electronic"}, Styles: []string{"Techno"}, Year: 2012},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("candidates =\n%+v\nwant\n%+v", got, want)
	}
}

// Discogs numbers artists that share a name: "Disclosure (3)". The number
// must not cost the match.
func TestDiscogsParsesTheLiveSampleAndMatchesANumberedArtist(t *testing.T) {
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(liveSearchSample))
	})
	q := Query{Artist: "Disclosure", Title: "Latch"}
	got, err := d.Lookup(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	want := []Candidate{{Source: SourceDiscogs, Artist: "Disclosure (3)", Release: "Latch", Genres: []string{"Electronic"},
		Styles: []string{"House", "UK Garage"}, Label: "Universal Music", Year: 2013}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates =\n%+v\nwant\n%+v", got, want)
	}
	if m, ok := Rank(q, got); !ok || m.Band != BandStrong {
		t.Errorf("match = %+v (found %v); want %q to be a %s match for %q", m, ok, want[0].Artist, BandStrong, q.Artist)
	}
}

func TestDiscogsLookupSendsCredentialsAndQuery(t *testing.T) {
	var gotReq *http.Request
	var types []string
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		gotReq = r
		types = append(types, r.URL.Query().Get(paramType))
		w.Write([]byte(searchFixture))
	})
	q := fixtureQuery
	if _, err := d.Lookup(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	// Answered by the first search, which is the one for masters.
	if want := discogsSearchTypes[:1]; !reflect.DeepEqual(types, want) || want[0] != typeMaster {
		t.Fatalf("searched %v, want %v", types, want)
	}
	if got := gotReq.Header.Get("Authorization"); got != discogsAuthPrefix+testToken {
		t.Errorf("Authorization = %q", got)
	}
	if got := gotReq.Header.Get("User-Agent"); got != UserAgent {
		t.Errorf("User-Agent = %q", got)
	}
	if gotReq.URL.Path != searchPath {
		t.Errorf("path = %q, want %q", gotReq.URL.Path, searchPath)
	}
	if got := gotReq.URL.Query().Get(paramArtist); got != q.Artist {
		t.Errorf("artist param = %q", got)
	}
	if got := gotReq.URL.Query().Get(paramTrack); got != q.Title {
		t.Errorf("track param = %q", got)
	}
	if got := gotReq.URL.Query().Get(paramPerPage); got != discogsPerPage {
		t.Errorf("%s param = %q, want %q", paramPerPage, got, discogsPerPage)
	}
}

func TestDiscogsUnauthorized(t *testing.T) {
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
	if !errors.Is(err, ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized", err)
	}
}

func TestDiscogsRetriesAfterRateLimit(t *testing.T) {
	calls := 0
	d, slept := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(searchFixture))
	})
	got, err := d.Lookup(context.Background(), fixtureQuery)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %d candidates, err %v", len(got), err)
	}
	if want := []time.Duration{7 * time.Second}; !reflect.DeepEqual(*slept, want) {
		t.Errorf("slept %v, want %v", *slept, want)
	}
}

func TestDiscogsGivesUpWhenAlwaysRateLimited(t *testing.T) {
	calls := 0
	d, slept := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
	if !errors.Is(err, ErrThrottled) {
		t.Errorf("err = %v, want ErrThrottled", err)
	}
	if calls != maxRetries+1 {
		t.Errorf("calls = %d, want %d", calls, maxRetries+1)
	}
	// With no Retry-After header every retry waits RetryWait.
	var want []time.Duration
	for i := 0; i < maxRetries; i++ {
		want = append(want, d.RetryWait)
	}
	if d.RetryWait <= 0 || !reflect.DeepEqual(*slept, want) {
		t.Errorf("slept %v, want %v", *slept, want)
	}
}

func TestDiscogsServerErrorIsAnError(t *testing.T) {
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	if _, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"}); err == nil {
		t.Error("want an error for HTTP 500")
	}
}

func TestDiscogsPacesRequests(t *testing.T) {
	d, slept := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(searchFixture))
	})
	d.Interval = time.Second
	d.Now = func() time.Time { return time.Unix(1000, 0) }
	for i := 0; i < 2; i++ {
		if _, err := d.Lookup(context.Background(), fixtureQuery); err != nil {
			t.Fatal(err)
		}
	}
	if want := []time.Duration{time.Second}; !reflect.DeepEqual(*slept, want) {
		t.Errorf("slept %v, want %v (only the second request waits)", *slept, want)
	}
}

func TestDiscogsStopsOnCancelledContext(t *testing.T) {
	calls := 0
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := d.Lookup(ctx, Query{Artist: "A", Title: "T"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if calls != 0 {
		t.Errorf("sent %d requests after cancellation", calls)
	}
}

func TestDiscogsErrorsDoNotLeakToken(t *testing.T) {
	const token = "secret-token-value"
	for name, status := range map[string]int{"server error": http.StatusInternalServerError, "throttled": http.StatusTooManyRequests} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))
		d := NewDiscogs(token, srv.URL)
		d.Interval = 0
		d.RetryWait = 0
		recordSleeps(&d.fetcher)
		_, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
		srv.Close()
		if err == nil || strings.Contains(err.Error(), token) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// A transport failure wraps a url.Error; it must not carry the token either.
	srv := httptest.NewServer(http.NotFoundHandler())
	d := NewDiscogs(token, srv.URL)
	srv.Close()
	_, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
	if err == nil || strings.Contains(err.Error(), token) {
		t.Errorf("transport failure: err = %v", err)
	}
}

func TestDiscogsRetriesServiceUnavailableLikeRateLimit(t *testing.T) {
	calls := 0
	d, slept := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(searchFixture))
	})
	got, err := d.Lookup(context.Background(), fixtureQuery)
	if err != nil || len(got) != 2 || calls != 2 {
		t.Fatalf("got %d candidates after %d calls, err %v", len(got), calls, err)
	}
	if want := []time.Duration{d.RetryWait}; !reflect.DeepEqual(*slept, want) {
		t.Errorf("slept %v, want %v", *slept, want)
	}
}

func TestDiscogsPaceSleepsOnlyTheRestOfTheInterval(t *testing.T) {
	d, slept := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(searchFixture))
	})
	const interval, elapsed = time.Second, 400 * time.Millisecond
	now := time.Unix(1000, 0)
	d.Interval = interval
	d.Now = func() time.Time { return now }
	for i := 0; i < 2; i++ {
		if _, err := d.Lookup(context.Background(), fixtureQuery); err != nil {
			t.Fatal(err)
		}
		now = now.Add(elapsed)
	}
	if want := []time.Duration{interval - elapsed}; !reflect.DeepEqual(*slept, want) {
		t.Errorf("slept %v, want %v", *slept, want)
	}
}

func TestDiscogsResponseWithoutResultsIsAnError(t *testing.T) {
	for _, body := range []string{`{}`, `{"message":"x"}`, `{"results":null}`} {
		d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(body))
		})
		if got, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"}); err == nil {
			t.Errorf("body %s: got %v with no error; a response without results must not look like a no-match", body, got)
		}
	}
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"results":[]}`))
	})
	if got, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"}); err != nil || len(got) != 0 {
		t.Errorf("an empty results array is a valid no-match; got %v, %v", got, err)
	}
}

func TestDiscogsSkipsLookupsWithoutArtistOrTitle(t *testing.T) {
	calls := 0
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte(searchFixture))
	})
	for _, q := range []Query{{Artist: "", Title: "T"}, {Artist: "A", Title: ""}, {Artist: " \t", Title: "T"}, {Artist: "A", Title: "  "}} {
		if got, err := d.Lookup(context.Background(), q); got != nil || err != nil {
			t.Errorf("Lookup(%+v) = %v, %v; want nil, nil", q, got, err)
		}
	}
	if calls != 0 {
		t.Errorf("sent %d requests for queries with nothing to search for", calls)
	}
}

func TestSleepReturnsAtOnceWhenTheContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	// The default sleep, as newFetcher installs it.
	go func() { done <- newFetcher(0, 0, 0).Sleep(ctx, 150*time.Millisecond) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(50 * time.Millisecond):
		t.Error("the sleep ignored the cancelled context and waited the full duration")
	}
}

func TestSleepWaitsTheWholeDurationWhileTheContextLives(t *testing.T) {
	// The one real wait in these tests: short, but long enough to tell a sleep
	// from a return.
	const d = 20 * time.Millisecond
	start := time.Now()
	err := newFetcher(0, 0, 0).Sleep(context.Background(), d)
	if elapsed := time.Since(start); err != nil || elapsed < d {
		t.Errorf("Sleep returned %v after %v; want nil after at least %v", err, elapsed, d)
	}
}

func TestBodyExcerptRemovesASecretThatStraddlesTheCut(t *testing.T) {
	// The secret starts inside the first maxErrBody bytes and ends beyond them:
	// cutting first would leave its first half in the excerpt, unredacted.
	half := len(testToken) / 2
	body := strings.Repeat("x", maxErrBody-half) + testToken + " and more"
	got := bodyExcerpt([]byte(body), []string{testToken})
	if strings.Contains(got, testToken[:half]) {
		t.Errorf("the excerpt carries the start of the secret (%q): %q", testToken[:half], got)
	}
	if len(got) > maxErrBody {
		t.Errorf("the excerpt is %d bytes, want at most %d", len(got), maxErrBody)
	}
}

func TestBodyExcerptIgnoresAnEmptySecret(t *testing.T) {
	// MusicBrainz has no credential, and a source may pass an unset one: an
	// empty secret "found" between every two characters must change nothing.
	body := []byte("plain words from the server")
	got, want := bodyExcerpt(body, []string{""}), bodyExcerpt(body, nil)
	if got != want || got != string(body) {
		t.Errorf("with an empty secret the excerpt is %q, want it unchanged: %q", got, body)
	}
}

func TestDiscogsStopsWhenTheRetryWaitIsCancelled(t *testing.T) {
	calls := 0
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// A distinct error tells "the wait reported it" apart from the next
	// attempt noticing the cancelled context by itself.
	errWait := errors.New("cancelled during the wait")
	d.Sleep = func(context.Context, time.Duration) error {
		cancel()
		return errWait
	}
	_, err := d.Lookup(ctx, Query{Artist: "A", Title: "T"})
	if !errors.Is(err, errWait) {
		t.Errorf("err = %v, want the wait's error", err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1: no request after a cancelled wait", calls)
	}
}

func TestDiscogsStopsWhenThePacingWaitIsCancelled(t *testing.T) {
	calls := 0
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte(searchFixture))
	})
	d.Interval = time.Second
	d.Now = func() time.Time { return time.Unix(1000, 0) }
	if _, err := d.Lookup(context.Background(), fixtureQuery); err != nil {
		t.Fatal(err)
	}
	errWait := errors.New("cancelled during the wait")
	d.Sleep = func(context.Context, time.Duration) error { return errWait }
	_, err := d.Lookup(context.Background(), fixtureQuery)
	if !errors.Is(err, errWait) || calls != 1 {
		t.Errorf("err = %v after %d calls; want the wait's error and no second request", err, calls)
	}
}

func TestRetryAfterIsCappedAndCannotOverflow(t *testing.T) {
	for _, header := range []string{
		strconv.Itoa(int(maxRetryAfter/time.Second) + 1),
		strconv.Itoa(math.MaxInt64), // times a second overflows to a negative wait
	} {
		calls := 0
		d, slept := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.Header().Set("Retry-After", header)
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Write([]byte(`{"results":[]}`))
		})
		if _, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"}); err != nil {
			t.Fatal(err)
		}
		if want := []time.Duration{maxRetryAfter}; !reflect.DeepEqual(*slept, want) {
			t.Errorf("Retry-After %s: slept %v, want %v", header, *slept, want)
		}
	}
}

func TestDiscogsErrorCarriesTheResponseBody(t *testing.T) {
	const reason = "Query time exceeded"
	const token = "secret-token-value"
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusInternalServerError)
		// A hostile or careless server: control characters, the credentials
		// echoed back, and far more text than belongs in an error.
		w.Write([]byte("{\"message\":\"" + reason + "\x1b[31m\n\"} " + auth + " " + token + strings.Repeat("x", 10*maxErrBody)))
	}))
	defer srv.Close()
	d := NewDiscogs(token, srv.URL)
	d.Interval = 0
	_, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("err = %v, want it to quote the response body (%q)", err, reason)
	}
	msg := err.Error()
	if !strings.Contains(auth, token) {
		t.Fatalf("test is broken: the request carried no token (Authorization %q)", auth)
	}
	if strings.Contains(msg, token) {
		t.Errorf("the error leaks the token: %s", msg)
	}
	if strings.ContainsFunc(msg, unicode.IsControl) {
		t.Errorf("the error carries control characters: %q", msg)
	}
	if len(msg) > maxErrBody+100 {
		t.Errorf("the error is %d bytes; the body excerpt should stop near %d", len(msg), maxErrBody)
	}
}

// The first five of 88 results of a live search of 2026-11-30 with type=master,
// artist "Boney M", track "Daddy Cool", trimmed to the keys that are read. The
// original is the Hansa single of 1976; the release search had answered with a
// US pressing on Atlantic.
const boneyMMasters = `{"pagination":{},"results":[
 {"type":"master","title":"Boney M. - Daddy Cool Part 2","label":["Not On Label (Boney M.)"],"genre":["Electronic"],"style":["House","Disco"],"community":{"want":3,"have":54}},
 {"type":"master","title":"Boney M* - Daddy Cool 2001","year":"2001","label":["BMG"],"genre":["Electronic"],"style":["Disco"],"community":{"want":9,"have":87}},
 {"type":"master","title":"Boney M* - Daddy Cool / Ma Baker","year":"1979","label":["Atlantic","Atlantic Disco Oldies"],"genre":["Electronic"],"style":["Funk","Disco"],"community":{"want":11,"have":130}},
 {"type":"master","title":"Boney M. - Special Edition EP","year":"2003","label":["Classic Pictures Entertainment"],"genre":["Electronic"],"style":["Funk","Disco"],"community":{"want":2,"have":17}},
 {"type":"master","title":"Boney M. - Daddy Cool / No Women No Cry","year":"1976","label":["Hansa International","Hansa"],"genre":["Electronic"],"style":["Disco"],"community":{"want":700,"have":14926}}
]}`

// All five results of the same day's type=master search for artist "First
// Choice", track "Dr.Love". The track is from the album Delusions, on Gold Mind
// in 1977; the release search had answered with an Argentine pressing.
const firstChoiceMasters = `{"pagination":{},"results":[
 {"type":"master","title":"First Choice - Let No Man Put Asunder / Love Thang / Dr. Love","label":["Salsoul Classics"],"genre":["Funk / Soul"],"style":["Disco"],"community":{"want":40,"have":139}},
 {"type":"master","title":"First Choice - Dr Love / Let No Man Put Asunder","year":"2006","label":["Velocity Recordings"],"genre":["Funk / Soul"],"style":["Disco"],"community":{"want":20,"have":68}},
 {"type":"master","title":"First Choice - Delusions","year":"1977","label":["Gold Mind Records"],"genre":["Funk / Soul"],"style":["Soul","Disco"],"community":{"want":900,"have":2132}},
 {"type":"master","title":"First Choice - Greatest Hits","year":"1992","label":["Salsoul Records"],"genre":["Funk / Soul"],"style":["Soul","Funk","Disco"],"community":{"want":60,"have":216}},
 {"type":"master","title":"First Choice / Ripple - Dr. Love / The Beat Goes On","year":"1997","label":["Salsoul Records"],"genre":["Funk / Soul"],"style":["Disco","Funk"],"community":{"want":50,"have":187}}
]}`

const noResults = `{"results":[]}`

// typedDiscogs serves a body for each search type and records, in order, the
// type and page size of every request.
func typedDiscogs(t *testing.T, bodies map[string]string) (d *Discogs, types, pages *[]string) {
	t.Helper()
	types, pages = new([]string), new([]string)
	d, _ = newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		typ := r.URL.Query().Get(paramType)
		*types = append(*types, typ)
		*pages = append(*pages, r.URL.Query().Get(paramPerPage))
		body, ok := bodies[typ]
		if !ok {
			body = noResults
		}
		w.Write([]byte(body))
	})
	return d, types, pages
}

// The two tracks whose labels the first real dry run got wrong.
func TestDiscogsPicksTheOriginalAmongTheLiveMasters(t *testing.T) {
	for _, tc := range []struct {
		q       Query
		masters string
		label   string
		year    int
	}{
		{Query{Artist: "Boney M", Title: "Daddy Cool"}, boneyMMasters, "Hansa International", 1976},
		{Query{Artist: "First Choice", Title: "Dr.Love"}, firstChoiceMasters, "Gold Mind Records", 1977},
	} {
		d, types, _ := typedDiscogs(t, map[string]string{typeMaster: tc.masters})
		cands, err := d.Lookup(context.Background(), tc.q)
		if err != nil {
			t.Fatal(err)
		}
		m, ok := Rank(tc.q, cands)
		if !ok || m.Band != BandStrong || m.Candidate.Label != tc.label || m.Candidate.Year != tc.year {
			t.Errorf("%s: picked %q, %d (%s, found %v); want %q, %d",
				tc.q.Artist, m.Candidate.Label, m.Candidate.Year, m.Band, ok, tc.label, tc.year)
		}
		// A usable answer from the masters is the only request.
		if want := []string{typeMaster}; !reflect.DeepEqual(*types, want) {
			t.Errorf("%s: searched %v, want %v", tc.q.Artist, *types, want)
		}
	}
}

func TestDiscogsReadsHowManyOwnARelease(t *testing.T) {
	cands, err := parseDiscogs([]byte(boneyMMasters), testMaxYear)
	if err != nil || len(cands) != 5 {
		t.Fatalf("%d candidates, err %v", len(cands), err)
	}
	var got []int
	for _, c := range cands {
		got = append(got, c.Popularity)
	}
	if want := []int{54, 87, 130, 17, 14926}; !reflect.DeepEqual(got, want) {
		t.Errorf("popularity = %v, want community.have of each: %v", got, want)
	}
	// A result without the count is unknown, not an error.
	plain, err := parseDiscogs([]byte(searchFixture), testMaxYear)
	if err != nil || len(plain) == 0 || plain[0].Popularity != 0 {
		t.Errorf("without community.have: %+v, err %v; want popularity 0", plain, err)
	}
}

// Discogs's placeholder for a self-release is not a label, however many own it.
func TestDiscogsNeverTakesNotOnLabelForALabel(t *testing.T) {
	if !strings.Contains(boneyMMasters, notOnLabel) {
		t.Fatalf("test is broken: the fixture has no %q entry", notOnLabel)
	}
	// The same entry, now the one everybody owns.
	popular := strings.Replace(boneyMMasters, `"have":54}`, `"have":99999}`, 1)
	if popular == boneyMMasters {
		t.Fatal("test is broken: the fixture's first entry was not changed")
	}
	for name, body := range map[string]string{"as it came": boneyMMasters, "most popular": popular} {
		cands, err := parseDiscogs([]byte(body), testMaxYear)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cands {
			if strings.Contains(c.Label, notOnLabel) {
				t.Errorf("%s: candidate label %q", name, c.Label)
			}
		}
		m, ok := Rank(Query{Artist: "Boney M", Title: "Daddy Cool"}, cands)
		if !ok || strings.Contains(m.Candidate.Label, notOnLabel) {
			t.Errorf("%s: picked label %q (found %v)", name, m.Candidate.Label, ok)
		}
	}
}

func TestDiscogsSearchesReleasesWhenTheMastersHaveNothingUsable(t *testing.T) {
	q := fixtureQuery
	other := `{"results":[{"title":"Somebody Else - Other Release","year":"1999","label":["Other Label"]}]}`
	for name, masters := range map[string]string{"no masters": noResults, "only another artist's": other} {
		d, types, pages := typedDiscogs(t, map[string]string{typeMaster: masters, typeRelease: searchFixture})
		cands, err := d.Lookup(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(*types, discogsSearchTypes) || !reflect.DeepEqual(discogsSearchTypes, []string{typeMaster, typeRelease}) {
			t.Errorf("%s: searched %v, want %v then %v", name, *types, typeMaster, typeRelease)
		}
		for _, page := range *pages {
			if page != discogsPerPage {
				t.Errorf("%s: %s = %q, want %q for every search", name, paramPerPage, page, discogsPerPage)
			}
		}
		// The usable set is returned alone.
		if len(cands) != 2 || cands[0].Artist != q.Artist || cands[1].Artist != q.Artist || !usable(q, cands) {
			t.Errorf("%s: candidates %+v; want the two releases and nothing of the masters", name, cands)
		}
	}
}

// With nothing usable in either search the candidates of both come back, so
// the skip line can still say how weak the best was.
func TestDiscogsReturnsBothSetsWhenNeitherIsUsable(t *testing.T) {
	q := fixtureQuery
	body := func(label string) string {
		return `{"results":[{"title":"Somebody Else - Other Release","label":["` + label + `"]}]}`
	}
	d, types, _ := typedDiscogs(t, map[string]string{typeMaster: body("From Masters"), typeRelease: body("From Releases")})
	cands, err := d.Lookup(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 || cands[0].Label != "From Masters" || cands[1].Label != "From Releases" {
		t.Errorf("candidates = %+v; want the master's and then the release's", cands)
	}
	if !reflect.DeepEqual(*types, discogsSearchTypes) {
		t.Errorf("searched %v, want %v", *types, discogsSearchTypes)
	}
	if usable(q, cands) {
		t.Error("test is broken: the candidates are usable")
	}
}

func TestDiscogsPageSizeIsLargerThanAHandful(t *testing.T) {
	// The first real run asked for five results; the original "Daddy Cool" was
	// the fifth of 88 masters.
	const firstRunPage = 5
	if n, err := strconv.Atoi(discogsPerPage); err != nil || n != discogsPageSize || n <= firstRunPage {
		t.Errorf("%s = %q (page size %d); want the page size, above %d", paramPerPage, discogsPerPage, discogsPageSize, firstRunPage)
	}
}

// search is one request as a title-variant test saw it.
type search struct{ Type, Track string }

// variantDiscogs answers a search whose track is known with artist's release
// of that name (the single of what was searched for), and any other with
// nothing. It records every search in order.
func variantDiscogs(t *testing.T, artist string, known ...string) (*Discogs, *[]search) {
	t.Helper()
	seen := new([]search)
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		s := search{r.URL.Query().Get(paramType), r.URL.Query().Get(paramTrack)}
		*seen = append(*seen, s)
		for _, k := range known {
			if s.Track == k {
				fmt.Fprintf(w, `{"results":[{"title":%q,"year":"1977","label":["Test Label"],"style":["Disco"]}]}`, artist+discogsTitleSeparator+s.Track)
				return
			}
		}
		w.Write([]byte(noResults))
	})
	return d, seen
}

// everySearch is the searches a lookup makes when none finds anything: for
// each title, every search type.
func everySearch(titles ...string) []search {
	var all []search
	for _, title := range titles {
		for _, typ := range discogsSearchTypes {
			all = append(all, search{typ, title})
		}
	}
	return all
}

// "Stayin Alive 1977 (Disco Purrfection Version)" found nothing in the first
// real run; "Stayin Alive" found 56. What the bare title finds is the
// original, which does not answer for the version: every search is made, and
// the original comes back so the skip line can name it.
func TestDiscogsTriesTheTitleWithoutItsBrackets(t *testing.T) {
	const tagged, stripped = "Stayin Alive 1977 (Disco Purrfection Version)", "Stayin Alive 1977"
	q := Query{Artist: "Bee Gees", Title: tagged}

	d, seen := variantDiscogs(t, q.Artist, stripped)
	cands, err := d.Lookup(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if want := everySearch(tagged, stripped); !reflect.DeepEqual(*seen, want) {
		t.Errorf("searched\n%v\nwant\n%v", *seen, want)
	}
	// The original, once from each search type of the bare title.
	if m, ok := Rank(q, cands); len(cands) != len(discogsSearchTypes) || !ok || !m.OtherVersion || m.Candidate.Release != stripped || usable(q, cands) {
		t.Fatalf("candidates %+v, match %+v; want the original %q from each search, marked as another version", cands, m, stripped)
	}

	// Found as tagged, on a release of that version: one request.
	d, seen = variantDiscogs(t, q.Artist, tagged)
	cands, err = d.Lookup(context.Background(), q)
	if m, _ := Rank(q, cands); err != nil || len(cands) != 1 || m.OtherVersion || len(*seen) != 1 {
		t.Errorf("found as tagged: candidates %+v after %d requests, err %v; want the version's own release after one request", cands, len(*seen), err)
	}

	// Found nowhere: every variant in every search, and no more.
	d, seen = variantDiscogs(t, q.Artist)
	cands, err = d.Lookup(context.Background(), q)
	if err != nil || len(cands) != 0 || !reflect.DeepEqual(*seen, everySearch(tagged, stripped)) {
		t.Errorf("found nowhere: candidates %+v, err %v, searched %v; want %v", cands, err, *seen, everySearch(tagged, stripped))
	}
	// One artist variant: every search for every title variant, which is within
	// what Pacing promises.
	most := d.Pacing()[0].PerTrack
	if len(*seen) != len(discogsSearchTypes)*maxTitleVariants || len(*seen) > most || most != discogsMaxRequests {
		t.Errorf("%d requests for one track; want %d searches times %d title variants, within the %d Pacing names (%d)",
			len(*seen), len(discogsSearchTypes), maxTitleVariants, most, discogsMaxRequests)
	}
}

func TestDiscogsMakesNoMoreRequestsForATitleWithoutBrackets(t *testing.T) {
	q := Query{Artist: "Bee Gees", Title: "Stayin Alive"}
	d, seen := variantDiscogs(t, q.Artist)
	if _, err := d.Lookup(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if want := everySearch(q.Title); !reflect.DeepEqual(*seen, want) {
		t.Errorf("searched %v, want %v", *seen, want)
	}
}

// buildTagged is buildOne for a file tagged with q.
func buildTagged(t *testing.T, q Query, src Source) *Plan {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, q.Artist, q.Title, Fields{})
	p, err := Build(context.Background(), []Track{{Path: path}}, src, AllFields(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// What Discogs holds under the bare title describes the original, not the
// remix: nothing is proposed from it, however well the artist scores.
func TestARemixFoundOnlyWithoutItsBracketIsSkippedAndSaysSo(t *testing.T) {
	const bracket = "(Purple Disco Machine Remix)"
	q := Query{Artist: "Gorillaz", Title: "Andromeda (feat. D.R.A.M.) " + bracket}
	d, seen := variantDiscogs(t, q.Artist, "Andromeda")
	p := buildTagged(t, q, d)
	want := ReasonOtherVersion + ": " + fmt.Sprintf(otherVersionDetail, "Andromeda", bracket)
	if len(p.Entries) != 0 || len(p.Skipped) != 1 || p.Skipped[0].Reason != want || len(p.Failed) != 0 {
		t.Errorf("entries %+v, skipped %+v, failed %+v; want one skip: %s", p.Entries, p.Skipped, p.Failed, want)
	}
	// The featuring credit is never sent; the remix bracket is, first. The
	// original does not end the search.
	if want := everySearch("Andromeda "+bracket, "Andromeda"); !reflect.DeepEqual(*seen, want) {
		t.Errorf("searched\n%v\nwant\n%v", *seen, want)
	}
}

func TestAnOriginalMixFoundWithoutItsBracketStaysStrong(t *testing.T) {
	q := Query{Artist: "Test Artist", Title: "Bonga (Original Mix)"}
	d, seen := variantDiscogs(t, q.Artist, "Bonga")
	p := buildTagged(t, q, d)
	if len(p.Entries) != 1 || p.Entries[0].Band != BandStrong || p.Entries[0].Note != "" {
		t.Errorf("entries %+v, skipped %v; want one %s entry with no note", p.Entries, p.Skipped, BandStrong)
	}
	if want := append(everySearch(q.Title), search{typeMaster, "Bonga"}); !reflect.DeepEqual(*seen, want) {
		t.Errorf("searched\n%v\nwant\n%v", *seen, want)
	}
}

// artistSearch is one request as an artist-variant test saw it.
type artistSearch struct{ Artist, Type, Track string }

// artistDiscogs answers a search whose artist is a key of known with the
// single of the searched track, credited to that key's value (Discogs answers
// a search for one artist with releases credited to several), and any other
// with nothing. It records every search in order.
func artistDiscogs(t *testing.T, known map[string]string) (*Discogs, *[]artistSearch) {
	t.Helper()
	seen := new([]artistSearch)
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query()
		s := artistSearch{v.Get(paramArtist), v.Get(paramType), v.Get(paramTrack)}
		*seen = append(*seen, s)
		if credited, ok := known[s.Artist]; ok {
			fmt.Fprintf(w, `{"results":[{"title":%q,"year":"2013","label":["Test Label"],"style":["Funk"]}]}`, credited+" - "+s.Track)
			return
		}
		w.Write([]byte(noResults))
	})
	return d, seen
}

// Measured live in the second real dry run (2026-11-30): type=master with
// artist "Daft Punk feat. Pharrell Williams", track "Get Lucky" found nothing
// and artist "Daft Punk" two results; "Major Lazer feat. MØ & DJ Snake" /
// "Lean On" nothing and "Major Lazer" four.
func TestDiscogsSearchesForTheArtistWithoutTheFeaturingCredit(t *testing.T) {
	for _, tc := range []struct {
		q     Query
		found string
	}{
		{Query{Artist: "Daft Punk feat. Pharrell Williams", Title: "Get Lucky"}, "Daft Punk"},
		{Query{Artist: "Major Lazer feat. MØ & DJ Snake", Title: "Lean On"}, "Major Lazer"},
	} {
		d, seen := artistDiscogs(t, map[string]string{tc.found: tc.found})
		cands, err := d.Lookup(context.Background(), tc.q)
		if err != nil {
			t.Fatal(err)
		}
		// Scored against the artist as tagged, the stripped artist is strong.
		if m, ok := Rank(tc.q, cands); !ok || m.Band != BandStrong || m.Candidate.Artist != tc.found {
			t.Errorf("%s: match %+v (found %v) from %d candidates; want a %s match by %q",
				tc.q.Artist, m, ok, len(cands), BandStrong, tc.found)
		}
		// One request, and the artist as tagged is never sent.
		if want := []artistSearch{{tc.found, typeMaster, tc.q.Title}}; !reflect.DeepEqual(*seen, want) {
			t.Errorf("%s: searched\n%v\nwant\n%v", tc.q.Artist, *seen, want)
		}
	}
}

// everyArtistSearch is the searches a lookup of q makes when none finds
// anything: for each artist variant, for each title variant, every search type.
func everyArtistSearch(q Query) []artistSearch {
	var all []artistSearch
	for _, artist := range artistVariants(q.Artist) {
		for _, title := range titleVariants(q.Title) {
			for _, typ := range discogsSearchTypes {
				all = append(all, artistSearch{artist, typ, title.Title})
			}
		}
	}
	return all
}

// A tag with a featuring credit, several artists and a bracketed title is the
// most one lookup can ask for.
func TestDiscogsTriesArtistVariantsInOrderAndWithinTheCap(t *testing.T) {
	q := Query{Artist: "Macklemore & Ryan Lewis feat. Wanz", Title: "Thrift Shop (Radio Edit)"}
	artists := artistVariants(q.Artist)
	if len(artists) != maxArtistVariants || len(titleVariants(q.Title)) != maxTitleVariants {
		t.Fatalf("test is broken: %q and %q do not have every variant", q.Artist, q.Title)
	}
	all := everyArtistSearch(q)
	if len(all) != discogsMaxRequests || maxArtistVariants*maxTitleVariants*len(discogsSearchTypes) > discogsMaxRequests {
		t.Fatalf("every variant in every search is %d requests; the cap is %d", len(all), discogsMaxRequests)
	}
	perArtist := len(all) / len(artists)

	// Found nowhere: everything is asked, in order, and that is what the pace
	// note is told.
	d, seen := artistDiscogs(t, nil)
	cands, err := d.Lookup(context.Background(), q)
	if err != nil || len(cands) != 0 || !reflect.DeepEqual(*seen, all) {
		t.Errorf("found nowhere: candidates %+v, err %v, searched\n%v\nwant\n%v", cands, err, *seen, all)
	}
	if most := d.Pacing()[0].PerTrack; most != discogsMaxRequests || len(*seen) != most {
		t.Errorf("%d requests; Pacing says at most %d, want %d", len(*seen), most, discogsMaxRequests)
	}
	for _, s := range *seen {
		if s.Artist == q.Artist {
			t.Errorf("the artist as tagged was sent: %+v", s)
		}
	}

	// Found under the artist without the credit: the first request answers.
	d, seen = artistDiscogs(t, map[string]string{artists[0]: artists[0]})
	if cands, err = d.Lookup(context.Background(), q); err != nil || !usable(q, cands) || !reflect.DeepEqual(*seen, all[:1]) {
		t.Errorf("found without the credit: candidates %+v, err %v, searched %v; want %v", cands, err, *seen, all[:1])
	}

	// Found only under the first artist alone, on a release credited to both:
	// every search for the first variant, then one.
	d, seen = artistDiscogs(t, map[string]string{artists[1]: artists[0]})
	cands, err = d.Lookup(context.Background(), q)
	if err != nil || len(cands) != 1 || cands[0].Artist != artists[0] || !reflect.DeepEqual(*seen, all[:perArtist+1]) {
		t.Errorf("found under the first artist: candidates %+v, err %v, searched\n%v\nwant\n%v", cands, err, *seen, all[:perArtist+1])
	}

	// A release credited to the first artist alone is judged against the whole
	// tag, and is too weak here: the search goes on, and its candidates come
	// back with the rest so the skip line can say how weak the best was.
	d, seen = artistDiscogs(t, map[string]string{artists[1]: artists[1]})
	cands, err = d.Lookup(context.Background(), q)
	if err != nil || usable(q, cands) || len(cands) != perArtist || !reflect.DeepEqual(*seen, all) {
		t.Errorf("credited to the first artist alone: %d candidates (usable %v), err %v, %d requests; want %d weak ones after %d",
			len(cands), usable(q, cands), err, len(*seen), perArtist, len(all))
	}

	// The cap holds whatever the variants would add up to.
	d, seen = artistDiscogs(t, nil)
	d.maxRequests = perArtist + 1
	if _, err = d.Lookup(context.Background(), q); err != nil || !reflect.DeepEqual(*seen, all[:perArtist+1]) {
		t.Errorf("capped at %d: err %v, searched %v", d.maxRequests, err, *seen)
	}
}

// The type=master results of three live searches of 2026-11-30, in the second
// real dry run, as they were recorded: title, year, styles and community.have.
// Each track is on a single of its own name and on an album that far more
// people own, whose styles describe the whole album.
const (
	// artist "Mark Ronson", track "Valerie".
	markRonsonMasters = `{"pagination":{},"results":[
 {"type":"master","title":"Mark Ronson - Valerie","year":"2007","style":["Soul","Rhythm & Blues","Rock & Roll","Vocal"],"community":{"have":1920}},
 {"type":"master","title":"Mark Ronson - Version Sampler","year":"2007","style":["Pop Rock"],"community":{"have":180}},
 {"type":"master","title":"Mark Ronson - Version","year":"2007","style":["Instrumental","House","Jazz-Rock","Electro","Trip Hop"],"community":{"have":7754}},
 {"type":"master","title":"Mark Ronson Ft. Phantom Planet - Just","year":"2008","style":["Downtempo"],"community":{"have":455}}
]}`
	// The same search's album row alone.
	markRonsonAlbumOnly = `{"pagination":{},"results":[
 {"type":"master","title":"Mark Ronson - Version","year":"2007","style":["Instrumental","House","Jazz-Rock","Electro","Trip Hop"],"community":{"have":7754}}
]}`
	// artist "Daft Punk", track "Get Lucky".
	daftPunkMasters = `{"pagination":{},"results":[
 {"type":"master","title":"Daft Punk - Get Lucky","year":"2013","style":["Funk","Electro"],"community":{"have":7312}},
 {"type":"master","title":"Daft Punk - Random Access Memories","year":"2013","style":["Disco","Funk","Synth-pop","Electro","French House"],"community":{"have":205542}}
]}`
	// artist "Major Lazer", track "Lean On".
	majorLazerMasters = `{"pagination":{},"results":[
 {"type":"master","title":"Major Lazer - Peace Is The Mission","year":"2015","style":["Ragga","Dancehall","Dubstep","Bass Music","Bounce","Reggae"],"community":{"have":5184}},
 {"type":"master","title":"Major Lazer - Major Lazer","year":"2015","style":["House","Dubstep","Dancehall"],"community":{"have":47}},
 {"type":"master","title":"Major Lazer x DJ Snake Feat. MØ - Lean On","year":"2015","style":["Moombahton","Dancehall"],"community":{"have":450}},
 {"type":"master","title":"Major Lazer - Essentials","year":"2018","style":[],"community":{"have":1582}}
]}`
)

// The tracks as they are tagged in the library.
var (
	valerieQuery  = Query{Artist: "Mark Ronson", Title: "Valerie Ft. Amy Winehouse"}
	getLuckyQuery = Query{Artist: "Daft Punk feat. Pharrell Williams", Title: "Get Lucky"}
	leanOnQuery   = Query{Artist: "Major Lazer feat. MØ & DJ Snake", Title: "Lean On"}
)

// buildFromMasters is the one entry Build makes of q when the master search
// answers with masters. It fails the test when there is not exactly one.
func buildFromMasters(t *testing.T, q Query, masters string) Entry {
	t.Helper()
	d, _, _ := typedDiscogs(t, map[string]string{typeMaster: masters})
	p := buildTagged(t, q, d)
	if len(p.Entries) != 1 {
		t.Fatalf("%s: entries %+v, skipped %v", q.Title, p.Entries, p.Skipped)
	}
	return p.Entries[0]
}

// "Valerie" was proposed "Instrumental", the first style of the album
// "Version". The single is the release that is the track.
func TestTheGenreComesFromTheSingleWhenThereIsOne(t *testing.T) {
	for _, tc := range []struct {
		q       Query
		masters string
		matched string
		genre   string
	}{
		{valerieQuery, markRonsonMasters, "Mark Ronson", "Soul"},
		{getLuckyQuery, daftPunkMasters, "Daft Punk", "Funk"},
		// The single's artist names all three; it scores 1 against the tag, as
		// the album rows do, so it is among the tied and chosen as the single.
		{leanOnQuery, majorLazerMasters, "Major Lazer x DJ Snake Feat. MØ", "Moombahton"},
	} {
		e := buildFromMasters(t, tc.q, tc.masters)
		if e.New.Genre != tc.genre || e.Matched != tc.matched {
			t.Errorf("%s: genre %q from %q; want %q from %q", tc.q.Title, e.New.Genre, e.Matched, tc.genre, tc.matched)
		}
		if e.Band != BandStrong || e.Score != 1 || e.Note != "" {
			t.Errorf("%s: %s %v, note %q; want %s 1 with no note", tc.q.Title, e.Band, e.Score, e.Note, BandStrong)
		}
	}
}

// Found only on an album, a track gets the album's styles: that goes to review.
func TestATrackFoundOnlyOnAnAlbumIsMedium(t *testing.T) {
	e := buildFromMasters(t, valerieQuery, markRonsonAlbumOnly)
	if e.Score != 1 || e.Band != BandMedium {
		t.Errorf("%s %v; want %s whatever the score", e.Band, e.Score, BandMedium)
	}
	if want := fmt.Sprintf(noteAlbumFormat, "Version"); e.Note != want || e.New.Genre != "Instrumental" {
		t.Errorf("note %q, genre %q; want the album's first style for review, noted %q", e.Note, e.New.Genre, want)
	}
}

// Made after the second real dry run's result for "Coldplay - Hymn for the
// Weekend (Seeb Remix)", which came out strong with "Pop Rock": the single and
// the album of the original, and the same with a release of the remix itself.
// These are not recorded responses.
const (
	coldplayOriginals = `{"results":[
 {"title":"Coldplay - A Head Full Of Dreams","year":"2015","style":["Pop Rock","Alternative Rock"]},
 {"title":"Coldplay - Hymn For The Weekend","year":"2016","style":["Pop Rock"]}
]}`
	coldplayWithTheRemix = `{"results":[
 {"title":"Coldplay - A Head Full Of Dreams","year":"2015","style":["Pop Rock","Alternative Rock"]},
 {"title":"Coldplay - Hymn For The Weekend","year":"2016","style":["Pop Rock"]},
 {"title":"Coldplay - Hymn For The Weekend (Seeb Remix)","year":"2016","style":["Tropical House"]}
]}`
)

var seebRemixQuery = Query{Artist: "Coldplay", Title: "Hymn for the Weekend (Seeb Remix)"}

// A remix is not the original: with no release of the remix itself nothing is
// proposed, not even for review.
func TestARemixIsNotEnrichedFromTheOriginal(t *testing.T) {
	d, _, _ := typedDiscogs(t, map[string]string{typeMaster: coldplayOriginals, typeRelease: coldplayOriginals})
	p := buildTagged(t, seebRemixQuery, d)
	if len(p.Entries) != 0 {
		t.Fatalf("entries %+v; want none: only the original was found", p.Entries)
	}
	// A skip, not a failure, naming the original's single and the bracket.
	want := ReasonOtherVersion + ": " + fmt.Sprintf(otherVersionDetail, "Hymn For The Weekend", "(Seeb Remix)")
	if len(p.Skipped) != 1 || p.Skipped[0].Reason != want || len(p.Failed) != 0 {
		t.Errorf("skipped %+v, failed %+v; want one skip: %s", p.Skipped, p.Failed, want)
	}
	var out bytes.Buffer
	if err := Summary(&out, p); err != nil {
		t.Fatal(err)
	}
	if total := fmt.Sprintf("0 %s, 0 %s, 1 skipped, 0 lookups failed", BandStrong, BandMedium); !strings.Contains(out.String(), want) || !strings.Contains(out.String(), total) {
		t.Errorf("want the reason and %q in the summary:\n%s", total, out.String())
	}
}

func TestARemixIsEnrichedFromAReleaseOfThatRemix(t *testing.T) {
	e := buildFromMasters(t, seebRemixQuery, coldplayWithTheRemix)
	if e.New.Genre != "Tropical House" || e.Band != BandStrong || e.Note != "" {
		t.Errorf("genre %q, %s, note %q; want the remix's own style, %s, with no note", e.New.Genre, e.Band, e.Note, BandStrong)
	}
}

// A neutral bracket names no other version: the single is the track.
func TestAnOriginalMixIsEnrichedFromTheSingle(t *testing.T) {
	const single = `{"results":[{"title":"Avicii - Levels","year":"2011","style":["Progressive House"]}]}`
	e := buildFromMasters(t, Query{Artist: "Avicii", Title: "Levels (Original Mix)"}, single)
	if e.New.Genre != "Progressive House" || e.Band != BandStrong || e.Note != "" {
		t.Errorf("genre %q, %s, note %q; want the single's style, %s, with no note", e.New.Genre, e.Band, e.Note, BandStrong)
	}
}
