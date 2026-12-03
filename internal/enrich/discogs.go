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
	typeMaster        = "master"
	typeRelease       = "release"
	paramArtist       = "artist"
	paramTrack        = "track"
	paramPerPage      = "per_page"
	// discogsPageSize is how many results one search asks for. The right
	// answer is not always near the top: the original "Daddy Cool" was the
	// fifth of 88 masters.
	discogsPageSize = 50
	// discogsTitleSeparator sits between the artist and the release in a
	// result's title, "Mark Ronson - Version".
	discogsTitleSeparator = " - "
	// notOnLabel starts Discogs's placeholder for a release with no label,
	// "Not On Label (Artist Self-released)".
	notOnLabel = "Not On Label"
	// 60 requests a minute are allowed with a token; stay a little under.
	discogsInterval = 1100 * time.Millisecond
	// discogsTimeout is how long one request may take. Discogs is the source
	// the run depends on, so it is given time.
	discogsTimeout = 30 * time.Second
)

// discogsPerPage is discogsPageSize as the request carries it.
var discogsPerPage = strconv.Itoa(discogsPageSize)

// discogsSearchTypes are the searches one lookup may make, in order. A master
// stands for every pressing of a release and carries the original's year and
// label, where the release search answers with any one pressing (a US reissue,
// a promo compilation). Releases are searched only when the masters have no
// usable match: not everything has a master.
var discogsSearchTypes = []string{typeMaster, typeRelease}

// discogsCacheVersion is Discogs's own cache version (see Versioned). Raise it
// when the search parameters or what parseDiscogs makes of a response change,
// so that only the Discogs entries are looked up again.
// 2: masters are searched before releases, with a larger page, candidates
// carry Popularity, and a title is also searched for without its brackets
// (candidates carry Approx).
// 3: the artist is searched for without its featuring credit, and then the
// first of several artists alone; candidates carry Release and no longer
// Approx, and a remix is not answered by a search that found only the original.
// 4: a year is kept only when it is one (see parseDiscogs). Cached candidates
// hold the year as it was parsed, so an older entry could still carry a year
// that is now refused, and Apply would write any that has four digits.
const discogsCacheVersion = 4

// discogsMaxRequests is the most search requests one lookup makes: every
// search type for every title variant of every artist variant.
const discogsMaxRequests = 8

// Discogs looks tracks up through the Discogs database search.
type Discogs struct {
	Token   string
	BaseURL string
	fetcher
	// maxRequests is discogsMaxRequests; a field so that a test can lower it.
	maxRequests int
}

// NewDiscogs returns a Discogs source. An empty baseURL means the real API.
func NewDiscogs(token, baseURL string) *Discogs {
	if baseURL == "" {
		baseURL = discogsBase
	}
	return &Discogs{Token: token, BaseURL: baseURL, maxRequests: discogsMaxRequests,
		fetcher: newFetcher(discogsInterval, time.Minute, discogsTimeout)}
}

func (d *Discogs) Name() string { return SourceDiscogs }

// Pacing is how far apart requests are spaced, and how many one track can
// take: discogsMaxRequests.
func (d *Discogs) Pacing() []Pacing {
	return []Pacing{{Source: d.Name(), Interval: d.Interval, PerTrack: discogsMaxRequests}}
}

func (d *Discogs) CacheVersion() int { return discogsCacheVersion }

// Lookup searches for q. Each of artistVariants(q.Artist) is tried in turn;
// for each one every one of titleVariants(q.Title), and for each of those
// every one of discogsSearchTypes, one paced request each and never more than
// discogsMaxRequests in all. The first search whose candidates hold a usable
// match (see usable) is the answer; candidates are judged against q as it
// stands, whichever variant found them, so for a remix only a release of that
// remix ends the search. When no search has a usable match, the candidates of
// all of them are returned together, so the caller can still report how weak
// the best was, or which original was all there is of a remix. With no artist
// or no title there is nothing to search for: that is a no-match, and no
// request is made.
func (d *Discogs) Lookup(ctx context.Context, q Query) ([]Candidate, error) {
	if strings.TrimSpace(queryText(q.Artist)) == "" || strings.TrimSpace(queryText(q.Title)) == "" {
		return nil, nil
	}
	var unusable []Candidate
	requests := 0
	for _, artist := range artistVariants(q.Artist) {
		artist = queryText(artist)
		if strings.TrimSpace(artist) == "" {
			continue
		}
		for _, variant := range titleVariants(q.Title) {
			title := queryText(variant.Title)
			if strings.TrimSpace(title) == "" {
				continue
			}
			for _, typ := range discogsSearchTypes {
				if requests >= d.maxRequests {
					return unusable, nil
				}
				requests++
				cands, err := d.search(ctx, typ, artist, title)
				if err != nil {
					return nil, err
				}
				if usable(q, cands) {
					return cands, nil
				}
				unusable = append(unusable, cands...)
			}
		}
	}
	return unusable, nil
}

// search makes one search request for results of type typ.
func (d *Discogs) search(ctx context.Context, typ, artist, title string) ([]Candidate, error) {
	v := url.Values{
		paramType:    {typ},
		paramArtist:  {artist},
		paramTrack:   {title},
		paramPerPage: {discogsPerPage},
	}
	body, err := d.get(ctx, d.BaseURL+searchPath+"?"+v.Encode(),
		map[string]string{"Authorization": discogsAuthPrefix + d.Token}, d.Token)
	if err != nil {
		return nil, fmt.Errorf("discogs: %w", err)
	}
	return parseDiscogs(body, d.Now().Year()+mbYearsAhead)
}

// discogsResult is one search hit. The response shape was confirmed against a
// live response on 2026-11-30: results[], each with title ("Artist - Release"),
// year (absent from some), label[], genre[], style[] and community.have (how
// many users own it), beside keys that are not read.
type discogsResult struct {
	Title string          `json:"title"`
	Year  json.RawMessage `json:"year"` // a string in the live response; tolerate a number
	Label []string        `json:"label"`
	Genre []string        `json:"genre"`
	Style []string        `json:"style"`
	// Community is absent from some results; Have is then 0, unknown.
	Community struct {
		Have int `json:"have"`
	} `json:"community"`
}

// parseDiscogs reads a search response. An empty results array is a no-match; a
// body with no results array at all (an error object, say) is an error, so it
// is never cached as one. A year is believed under the rule MusicBrainz's is
// (mbYear): four digits, from mbMinYear to maxYear. Discogs sends "0" and
// leaves the key out for a release with no year, and its data is typed in by
// users; anything else is 0, unknown, and never reaches a tag.
func parseDiscogs(body []byte, maxYear int) ([]Candidate, error) {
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
		artist, release, ok := strings.Cut(x.Title, discogsTitleSeparator)
		if !ok {
			continue
		}
		year := mbYear(strings.Trim(string(x.Year), `" `), maxYear)
		out = append(out, Candidate{
			Source:  SourceDiscogs,
			Artist:  strings.TrimSpace(artist),
			Release: strings.TrimSpace(release),

			Genres: x.Genre,
			Styles: x.Style,
			Label:  firstLabel(x.Label),
			Year:   year,

			Popularity: max(x.Community.Have, 0),
		})
	}
	return out, nil
}

// firstLabel skips Discogs's notOnLabel placeholder, which is not a label.
func firstLabel(labels []string) string {
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, notOnLabel) {
			return l
		}
	}
	return ""
}
