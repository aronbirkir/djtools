package enrich

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxRetries = 3
	maxBody    = 4 << 20
	// maxRetryAfter caps how long a server's Retry-After is honoured.
	maxRetryAfter = 2 * time.Minute
	// maxErrBody is how much of an error response's body goes into the error.
	maxErrBody = 200
)

// ErrThrottled means a service went on answering with a throttling status (429,
// or the 503 of a service that is busy or down) through every retry. The next
// lookup would meet the same wall after the same waits, so a run stops on it at
// once when it comes from the primary source; a Fallback stops asking a later
// source that returns it.
var ErrThrottled = errors.New("the service is rate-limiting or unavailable")

// msgTimedOut is the whole cause given for a request that ran out of time.
const msgTimedOut = "timed out"

// transportError is a request that failed before any response came: nothing
// listening, a timeout, a cancelled run. net/http reports these as a
// *url.Error, whose text opens with the method and the whole URL, and the URL
// holds the artist and the title being looked up. This keeps the cause and
// leaves the request out: its text is msgTimedOut for a timeout and the
// underlying error's otherwise, and it unwraps to that underlying error, so
// errors.Is still finds a cancellation or a deadline.
type transportError struct {
	cause   error
	timeout bool
}

func (e *transportError) Error() string {
	if e.timeout {
		return msgTimedOut
	}
	return e.cause.Error()
}

func (e *transportError) Unwrap() error { return e.cause }

// withoutRequest takes the request out of err when it is a *url.Error (see
// transportError); any other error is returned as it is.
func withoutRequest(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	return &transportError{cause: urlErr.Err, timeout: urlErr.Timeout()}
}

// fetcher is the HTTP plumbing both sources share: requests are spaced at least
// Interval apart, and a throttling response (429, or MusicBrainz's 503) is
// retried after the server's Retry-After, or RetryWait when it gives none.
// With a RetryFactor above 1 each further retry waits that many times longer
// than the one before; otherwise every retry waits RetryWait.
// Sleep does both kinds of waiting and returns early, with the context's
// error, when the context ends.
// It is not safe for concurrent use; lookups run one at a time.
type fetcher struct {
	Client    *http.Client
	UserAgent string
	Interval  time.Duration
	RetryWait time.Duration
	// RetryFactor multiplies the wait for each retry after the first.
	RetryFactor int
	Sleep       func(ctx context.Context, d time.Duration) error
	Now         func() time.Time
	last        time.Time
}

// newFetcher returns a fetcher whose requests are given up on after timeout:
// the whole of one request, from connecting to the last byte of the body. Each
// source names its own (discogsTimeout, mbTimeout); a test sets a tiny one on
// Client.
func newFetcher(interval, retryWait, timeout time.Duration) fetcher {
	return fetcher{
		Client:    &http.Client{Timeout: timeout},
		UserAgent: UserAgent,
		Interval:  interval,
		RetryWait: retryWait,
		Sleep:     sleepCtx,
		Now:       time.Now,
	}
}

func (f *fetcher) pace(ctx context.Context) error {
	if !f.last.IsZero() {
		if wait := f.Interval - f.Now().Sub(f.last); wait > 0 {
			if err := f.Sleep(ctx, wait); err != nil {
				return err
			}
		}
	}
	f.last = f.Now()
	return nil
}

// get returns the body of a 200 response. A 401 is ErrUnauthorized, and
// throttling that outlasts maxRetries is ErrThrottled. Any other status is an
// error that gives the status and quotes the start of the response body, with
// every one of secrets removed from it first, so credentials a server echoes
// back stay out of errors. A request that gets no response is an error with a
// short cause (see transportError). No error carries the request's URL: it
// holds what is being looked up, and belongs in no message.
func (f *fetcher) get(ctx context.Context, rawURL string, header map[string]string, secrets ...string) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := f.pace(ctx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, withoutRequest(err)
		}
		req.Header.Set("User-Agent", f.UserAgent)
		for k, v := range header {
			req.Header.Set(k, v)
		}
		resp, err := f.Client.Do(req)
		if err != nil {
			return nil, withoutRequest(err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		resp.Body.Close()
		if err != nil {
			return nil, readError(err)
		}
		switch resp.StatusCode {
		case http.StatusOK:
			return body, nil
		case http.StatusUnauthorized:
			return nil, ErrUnauthorized
		case http.StatusTooManyRequests, http.StatusServiceUnavailable:
			if attempt >= maxRetries {
				return nil, fmt.Errorf("%w: still throttled after %d retries (HTTP %d)", ErrThrottled, maxRetries, resp.StatusCode)
			}
			if err := f.Sleep(ctx, f.retryDelay(resp, attempt)); err != nil {
				return nil, err
			}
		default:
			if excerpt := bodyExcerpt(body, secrets); excerpt != "" {
				return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, excerpt)
			}
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
	}
}

// readError is the error for a response whose body could not be read to the
// end. A body cut off by the client's timeout is reported like any other
// timeout.
func readError(err error) error {
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return &transportError{cause: err, timeout: true}
	}
	return withoutRequest(err)
}

// retryDelay is how long to wait before retry number attempt+1: the server's
// Retry-After, capped at maxRetryAfter, or else the fetcher's own backoff.
func (f *fetcher) retryDelay(resp *http.Response, attempt int) time.Duration {
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		// Compare in seconds: a huge value times time.Second would overflow.
		if s >= int(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}
		return time.Duration(s) * time.Second
	}
	wait := f.RetryWait
	if f.RetryFactor > 1 {
		for i := 0; i < attempt; i++ {
			wait *= time.Duration(f.RetryFactor)
		}
	}
	return wait
}

// maxQueryRunes caps how much of an artist or of a title is sent to a service.
// Real names are far shorter; a tag holding something else must not become an
// oversized request.
const maxQueryRunes = 200

// queryText makes tag text safe to send as search text: control characters
// (NUL, tab, newline) become spaces, so the words around them stay apart, and
// the text is cut to maxQueryRunes. Ordinary text passes unchanged. The cache
// key is built from the query as given, not from this.
func queryText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if r := []rune(s); len(r) > maxQueryRunes {
		s = string(r[:maxQueryRunes])
	}
	return s
}

// bodyExcerpt is the start of an error response, made safe to print: secrets
// are removed before the cut (so a cut cannot leave half of one behind), then
// control characters are dropped and whitespace is collapsed.
func bodyExcerpt(body []byte, secrets []string) string {
	s := string(body)
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[redacted]")
		}
	}
	if len(s) > maxErrBody {
		s = s[:maxErrBody]
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// sleepCtx waits for d, or returns ctx's error as soon as ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
