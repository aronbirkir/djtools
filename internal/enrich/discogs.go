package enrich

import (
	"context"
	"encoding/json"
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
	paramArtist       = "artist"
	paramTrack        = "track"
	discogsPerPage    = "5"
	// 60 requests a minute are allowed with a token; stay a little under.
	discogsInterval = 1100 * time.Millisecond
)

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
	return &Discogs{Token: token, BaseURL: baseURL, fetcher: newFetcher(discogsInterval, time.Minute)}
}

func (d *Discogs) Name() string { return SourceDiscogs }

func (d *Discogs) Lookup(ctx context.Context, q Query) ([]Candidate, error) {
	v := url.Values{
		"type":      {"release"},
		paramArtist: {q.Artist},
		paramTrack:  {q.Title},
		"per_page":  {discogsPerPage},
	}
	body, err := d.get(ctx, d.BaseURL+searchPath+"?"+v.Encode(),
		map[string]string{"Authorization": discogsAuthPrefix + d.Token})
	if err != nil {
		return nil, fmt.Errorf("discogs: %w", err)
	}
	return parseDiscogs(body)
}

// discogsResult is one search hit. The response shape is taken from the Discogs
// API documentation and is yet to be confirmed against a live response.
type discogsResult struct {
	Title string          `json:"title"`
	Year  json.RawMessage `json:"year"` // a string in the docs; tolerate a number
	Label []string        `json:"label"`
	Genre []string        `json:"genre"`
	Style []string        `json:"style"`
}

func parseDiscogs(body []byte) ([]Candidate, error) {
	var r struct {
		Results []discogsResult `json:"results"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("discogs: decode: %w", err)
	}
	var out []Candidate
	for _, x := range r.Results {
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
