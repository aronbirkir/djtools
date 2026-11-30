package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// TokenEnv is the environment variable holding the Discogs personal token.
const TokenEnv = "DISCOGS_TOKEN"

const (
	discogsBase       = "https://api.discogs.com"
	discogsAuthPrefix = "Discogs token="
	searchPath        = "/database/search"
	paramType         = "type"
	typeRelease       = "release"
	paramArtist       = "artist"
	paramTrack        = "track"
	paramPerPage      = "per_page"
	discogsPerPage    = "5"
	// 60 requests a minute are allowed with a token; stay a little under.
	discogsInterval = 1100 * time.Millisecond
	// discogsTimeout is how long one request may take. Discogs is the source
	// the run depends on, so it is given time.
	discogsTimeout = 30 * time.Second
)

// discogsCacheVersion is Discogs's own cache version (see Versioned). Raise it
// when the search parameters or what parseDiscogs makes of a response change,
// so that only the Discogs entries are looked up again.
const discogsCacheVersion = 1

// Discogs looks tracks up through the Discogs database search.
type Discogs struct {
	Token   string
	BaseURL string
	fetcher
}

// NewDiscogs returns a Discogs source. An empty baseURL means the real API.
func NewDiscogs(token, baseURL string) *Discogs {
	if baseURL == "" {
		baseURL = discogsBase
	}
	return &Discogs{Token: token, BaseURL: baseURL, fetcher: newFetcher(discogsInterval, time.Minute, discogsTimeout)}
}

func (d *Discogs) Name() string { return SourceDiscogs }

// Pacing is how far apart requests are spaced.
func (d *Discogs) Pacing() []Pacing { return []Pacing{{Source: d.Name(), Interval: d.Interval}} }

func (d *Discogs) CacheVersion() int { return discogsCacheVersion }

// Lookup searches for q. With no artist or no title there is nothing to search
// for: that is a no-match, and no request is made.
func (d *Discogs) Lookup(ctx context.Context, q Query) ([]Candidate, error) {
	artist, title := queryText(q.Artist), queryText(q.Title)
	if strings.TrimSpace(artist) == "" || strings.TrimSpace(title) == "" {
		return nil, nil
	}
	v := url.Values{
		paramType:    {typeRelease},
		paramArtist:  {artist},
		paramTrack:   {title},
		paramPerPage: {discogsPerPage},
	}
	body, err := d.get(ctx, d.BaseURL+searchPath+"?"+v.Encode(),
		map[string]string{"Authorization": discogsAuthPrefix + d.Token}, d.Token)
	if err != nil {
		return nil, fmt.Errorf("discogs: %w", err)
	}
	return parseDiscogs(body)
}

// discogsResult is one search hit. The response shape was confirmed against a
// live response on 2026-11-30: results[], each with title ("Artist - Release"),
// year, label[], genre[] and style[], beside keys that are not read.
type discogsResult struct {
	Title string          `json:"title"`
	Year  json.RawMessage `json:"year"` // a string in the live response; tolerate a number
	Label []string        `json:"label"`
	Genre []string        `json:"genre"`
	Style []string        `json:"style"`
}

// parseDiscogs reads a search response. An empty results array is a no-match; a
// body with no results array at all (an error object, say) is an error, so it
// is never cached as one.
func parseDiscogs(body []byte) ([]Candidate, error) {
	var r struct {
		Results *[]discogsResult `json:"results"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("discogs: decode: %w", err)
	}
	if r.Results == nil {
		return nil, errors.New("discogs: the response has no results array")
	}
	var out []Candidate
	for _, x := range *r.Results {
		artist, _, ok := strings.Cut(x.Title, " - ")
		if !ok {
			continue
		}
		year, _ := strconv.Atoi(strings.Trim(string(x.Year), `" `))
		out = append(out, Candidate{
			Source: SourceDiscogs,
			Artist: strings.TrimSpace(artist),
			Genres: x.Genre,
			Styles: x.Style,
			Label:  firstLabel(x.Label),
			Year:   year,
		})
	}
	return out, nil
}

// firstLabel skips Discogs's "Not On Label" placeholder, which is not a label.
func firstLabel(labels []string) string {
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "Not On Label") {
			return l
		}
	}
	return ""
}
