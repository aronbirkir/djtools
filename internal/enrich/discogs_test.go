package enrich

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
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
		{Source: SourceDiscogs, Artist: "Test Artist", Genres: []string{"Electronic"}, Styles: []string{"Deep House", "Tech House"}, Label: "Test Label", Year: 2015},
		{Source: SourceDiscogs, Artist: "Test Artist", Genres: []string{"Electronic"}, Styles: []string{"Techno"}, Year: 2012},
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
	want := []Candidate{{Source: SourceDiscogs, Artist: "Disclosure (3)", Genres: []string{"Electronic"},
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
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		gotReq = r
		w.Write([]byte(`{"results":[]}`))
	})
	q := Query{Artist: "Test Artist", Title: "Test Track"}
	if _, err := d.Lookup(context.Background(), q); err != nil {
		t.Fatal(err)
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
	if got := gotReq.URL.Query().Get(paramType); got != typeRelease {
		t.Errorf("%s param = %q, want %q", paramType, got, typeRelease)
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
	got, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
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
		w.Write([]byte(`{"results":[]}`))
	})
	d.Interval = time.Second
	d.Now = func() time.Time { return time.Unix(1000, 0) }
	for i := 0; i < 2; i++ {
		if _, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"}); err != nil {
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
	got, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
	if err != nil || len(got) != 2 || calls != 2 {
		t.Fatalf("got %d candidates after %d calls, err %v", len(got), calls, err)
	}
	if want := []time.Duration{d.RetryWait}; !reflect.DeepEqual(*slept, want) {
		t.Errorf("slept %v, want %v", *slept, want)
	}
}

func TestDiscogsPaceSleepsOnlyTheRestOfTheInterval(t *testing.T) {
	d, slept := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"results":[]}`))
	})
	const interval, elapsed = time.Second, 400 * time.Millisecond
	now := time.Unix(1000, 0)
	d.Interval = interval
	d.Now = func() time.Time { return now }
	for i := 0; i < 2; i++ {
		if _, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"}); err != nil {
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
		w.Write([]byte(`{"results":[]}`))
	})
	d.Interval = time.Second
	d.Now = func() time.Time { return time.Unix(1000, 0) }
	if _, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"}); err != nil {
		t.Fatal(err)
	}
	errWait := errors.New("cancelled during the wait")
	d.Sleep = func(context.Context, time.Duration) error { return errWait }
	_, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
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
