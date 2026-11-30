package enrich

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	maxRetries = 3
	maxBody    = 4 << 20
)

// fetcher is the HTTP plumbing both sources share: requests are spaced at least
// Interval apart, and a throttling response (429, or MusicBrainz's 503) is
// retried after the server's Retry-After, or RetryWait when it gives none.
// It is not safe for concurrent use; lookups run one at a time.
type fetcher struct {
	Client    *http.Client
	UserAgent string
	Interval  time.Duration
	RetryWait time.Duration
	Sleep     func(time.Duration)
	Now       func() time.Time
	last      time.Time
}

func newFetcher(interval, retryWait time.Duration) fetcher {
	return fetcher{
		Client:    &http.Client{Timeout: 30 * time.Second},
		UserAgent: UserAgent,
		Interval:  interval,
		RetryWait: retryWait,
		Sleep:     time.Sleep,
		Now:       time.Now,
	}
}

func (f *fetcher) pace() {
	if !f.last.IsZero() {
		if wait := f.Interval - f.Now().Sub(f.last); wait > 0 {
			f.Sleep(wait)
		}
	}
	f.last = f.Now()
}

// get returns the body of a 200 response. A 401 is ErrUnauthorized.
func (f *fetcher) get(ctx context.Context, rawURL string, header map[string]string) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f.pace()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", f.UserAgent)
		for k, v := range header {
			req.Header.Set(k, v)
		}
		resp, err := f.Client.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		switch resp.StatusCode {
		case http.StatusOK:
			return body, nil
		case http.StatusUnauthorized:
			return nil, ErrUnauthorized
		case http.StatusTooManyRequests, http.StatusServiceUnavailable:
			if attempt >= maxRetries {
				return nil, fmt.Errorf("still throttled after %d retries (HTTP %d)", maxRetries, resp.StatusCode)
			}
			f.Sleep(f.retryDelay(resp))
		default:
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
	}
}

func (f *fetcher) retryDelay(resp *http.Response) time.Duration {
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		return min(time.Duration(s)*time.Second, 2*time.Minute)
	}
	return f.RetryWait
}
