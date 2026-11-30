package enrich

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const searchFixture = `{"results":[
 {"title":"Test Artist - Test Release","year":"2015","label":["Test Label"],"genre":["Electronic"],"style":["Deep House","Tech House"]},
 {"title":"Test Artist - Other Release","year":2012,"label":["Not On Label (Test Artist Self-released)"],"genre":["Electronic"],"style":["Techno"]},
 {"title":"no separator here","year":"2001"}
]}`

func newTestDiscogs(t *testing.T, h http.HandlerFunc) (*Discogs, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	d := NewDiscogs("test-token", srv.URL)
	slept := new([]time.Duration)
	d.Interval = 0
	d.Sleep = func(x time.Duration) { *slept = append(*slept, x) }
	return d, slept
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
	if got := gotReq.Header.Get("Authorization"); got != discogsAuthPrefix+"test-token" {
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
	d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := d.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
	if err == nil || errors.Is(err, ErrUnauthorized) {
		t.Errorf("err = %v, want a rate-limit error", err)
	}
	if calls != maxRetries+1 {
		t.Errorf("calls = %d, want %d", calls, maxRetries+1)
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
		d.Sleep = func(time.Duration) {}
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
