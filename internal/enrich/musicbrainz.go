package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	mbBase        = "https://musicbrainz.org"
	recordingPath = "/ws/2/recording"
	mbParamQuery  = "query"
	mbParamFormat = "fmt"
	mbFormatJSON  = "json"
	mbParamLimit  = "limit"
	mbLimit       = "5"
	// The search fields the query names.
	mbFieldRecording = "recording"
	mbFieldArtist    = "artist"
	// MusicBrainz is believed to ask for at most one request a second; stay a
	// little under. Not yet checked against its documentation.
	mbInterval = 1100 * time.Millisecond
	// MusicBrainz answers 503 when it is busy, in spells that a short flat wait
	// would sit inside. The first retry waits mbRetryWait and each later one
	// mbRetryFactor times longer (5s, 15s, 45s with maxRetries of 3), unless
	// the server names a wait itself.
	mbRetryWait   = 5 * time.Second
	mbRetryFactor = 3
	// mbTimeout is how long one request may take. MusicBrainz is optional help
	// and, in the first real run, took 11 to 20 seconds and more to answer: a
	// request that slow is given up on rather than waited for.
	mbTimeout = 10 * time.Second
)

// mbCacheVersion is MusicBrainz's own cache version (see Versioned). Raise it
// when the query or what parseMusicBrainz makes of a response changes, so that
// only the MusicBrainz entries are looked up again.
// 2: the query groups terms instead of quoting phrases, and a title is also
// searched for without its brackets (candidates carry Approx).
// 3: the artist is searched for without its featuring credit, and then the
// first of several artists alone; candidates no longer carry Approx, and a
// remix is not answered by a search that found only the original.
const mbCacheVersion = 3

// luceneSpecial holds the characters the Lucene query syntax gives a meaning
// to. Each is escaped with a backslash.
const luceneSpecial = `\+-&|!(){}[]^"~*?:/`

// MusicBrainz looks tracks up through the MusicBrainz recording search. It needs
// no key, only the User-Agent every request carries.
type MusicBrainz struct {
	BaseURL string
	fetcher
}

// NewMusicBrainz returns a MusicBrainz source. An empty baseURL means the real
// service.
func NewMusicBrainz(baseURL string) *MusicBrainz {
	if baseURL == "" {
		baseURL = mbBase
	}
	m := &MusicBrainz{BaseURL: baseURL, fetcher: newFetcher(mbInterval, mbRetryWait, mbTimeout)}
	m.RetryFactor = mbRetryFactor
	return m
}

func (m *MusicBrainz) Name() string { return SourceMusicBrainz }

// Pacing is how far apart requests are spaced, and how many one track can
// take: one for every title variant of every artist variant.
func (m *MusicBrainz) Pacing() []Pacing {
	return []Pacing{{Source: m.Name(), Interval: m.Interval, PerTrack: maxArtistVariants * maxTitleVariants}}
}

func (m *MusicBrainz) CacheVersion() int { return mbCacheVersion }

// Lookup searches for q, trying each of artistVariants(q.Artist) in turn and
// for each one every one of titleVariants(q.Title), one paced request each,
// and stopping at the first whose candidates hold a usable match (see usable);
// candidates are judged against q as it stands, so for a remix only a
// recording titled as that remix ends the search. When no variant has a usable
// match the candidates of all of them are returned together. With no artist or
// no title there is nothing to search for: that is a no-match, and no request
// is made.
func (m *MusicBrainz) Lookup(ctx context.Context, q Query) ([]Candidate, error) {
	if strings.TrimSpace(queryText(q.Artist)) == "" || strings.TrimSpace(queryText(q.Title)) == "" {
		return nil, nil
	}
	var unusable []Candidate
	for _, artist := range artistVariants(q.Artist) {
		if strings.TrimSpace(queryText(artist)) == "" {
			continue
		}
		for _, variant := range titleVariants(q.Title) {
			if strings.TrimSpace(queryText(variant.Title)) == "" {
				continue
			}
			cands, err := m.search(ctx, Query{Artist: artist, Title: variant.Title})
			if err != nil {
				return nil, err
			}
			if usable(q, cands) {
				return cands, nil
			}
			unusable = append(unusable, cands...)
		}
	}
	return unusable, nil
}

// search makes one search request for q as it stands.
func (m *MusicBrainz) search(ctx context.Context, q Query) ([]Candidate, error) {
	v := url.Values{
		mbParamQuery:  {luceneQuery(q)},
		mbParamFormat: {mbFormatJSON},
		mbParamLimit:  {mbLimit},
	}
	body, err := m.get(ctx, m.BaseURL+recordingPath+"?"+v.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("musicbrainz: %w", err)
	}
	return parseMusicBrainz(body, m.Now().Year()+mbYearsAhead)
}

// mbQueryFormat is the query: the recording field and its terms, then the
// artist field and its terms.
const mbQueryFormat = "%s:(%s) AND %s:(%s)"

// luceneQuery asks for recordings whose title has these words and whose artist
// has those, after queryText has tidied them: each field's words as a group
// of terms, "recording:(stayin alive 1977) AND artist:(bee gees)". Quoted
// phrases, as the query was at first, found nothing for a title the database
// spells another way.
func luceneQuery(q Query) string {
	return fmt.Sprintf(mbQueryFormat,
		mbFieldRecording, luceneTerms(queryText(q.Title)), mbFieldArtist, luceneTerms(queryText(q.Artist)))
}

// luceneTerms is the words of s as terms of a group: lower-cased, so that a
// word AND, OR or NOT is a word and not an operator, and each escaped.
func luceneTerms(s string) string {
	terms := strings.Fields(strings.ToLower(s))
	for i, term := range terms {
		terms[i] = lucene(term)
	}
	return strings.Join(terms, " ")
}

// lucene escapes s for use in a query, so that nothing in a tag can close the
// group it sits in or be read as query syntax.
func lucene(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(luceneSpecial, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// mbBroadGenres are the MusicBrainz genre and tag names that say as little as
// a Discogs broad genre ("Electronic") does. MusicBrainz lists them, voted on
// by users, beside specific ones ("deep house"), with nothing to tell the two
// kinds apart, so they are told apart here: these go to Candidate.Genres, which
// may only fill an empty genre, and every other name to Candidate.Styles, which
// may replace a generic one. Names are compared lower-cased. "house" is not
// here on purpose: it is a style. The live recording search (2026-11-30) sent
// neither genres nor tags, so for now nothing reaches this set.
var mbBroadGenres = map[string]bool{
	"electronic":  true,
	"rock":        true,
	"pop":         true,
	"hip hop":     true,
	"hip-hop":     true,
	"jazz":        true,
	"classical":   true,
	"folk":        true,
	"country":     true,
	"reggae":      true,
	"latin":       true,
	"blues":       true,
	"funk":        true,
	"soul":        true,
	"funk / soul": true,
	"r&b":         true,
	"metal":       true,
	"punk":        true,
	"world":       true,
	"soundtrack":  true,
	"dance":       true,
}

// mbMinVotes is how many votes a genre or tag needs to count, when the
// response says how many it has: one user's opinion is not enough to go on.
const mbMinVotes = 2

// A release year outside mbMinYear..(this year + mbYearsAhead) is not believed.
const (
	mbMinYear    = 1900
	mbYearsAhead = 1 // releases are announced ahead of their date
	mbYearDigits = 4
)

// mbVote is one genre or tag with the number of users who voted for it. Count
// is nil when the response carries no count.
type mbVote struct {
	Name  string `json:"name"`
	Count *int   `json:"count"`
}

// mbRecording is one search hit. The response shape was confirmed against a
// live response on 2026-11-30: recordings[], each with title, artist-credit[]
// (name and an optional joinphrase) and first-release-date, beside keys that
// are not read (id, score, length, video, disambiguation, artist-credit-id,
// releases). The recording search returned no genres and no tags, so
// MusicBrainz supplies only the year. Both are still read when a response
// carries them, tags when there are no genres, in case another query or a
// later version of the service sends them.
type mbRecording struct {
	Title        string `json:"title"`
	ArtistCredit []struct {
		Name       string `json:"name"`
		Joinphrase string `json:"joinphrase"`
	} `json:"artist-credit"`
	FirstReleaseDate string   `json:"first-release-date"`
	Genres           []mbVote `json:"genres"`
	Tags             []mbVote `json:"tags"`
}

// parseMusicBrainz reads a search response. An empty recordings array is a
// no-match; a body with no recordings array at all (an error object, say) is an
// error, so it is never cached as one. The recording search returns no label,
// so candidates carry none. A year after maxYear is not believed.
func parseMusicBrainz(body []byte, maxYear int) ([]Candidate, error) {
	var r struct {
		Recordings *[]mbRecording `json:"recordings"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("musicbrainz: decode: %w", err)
	}
	if r.Recordings == nil {
		return nil, errors.New("musicbrainz: the response has no recordings array")
	}
	var out []Candidate
	for _, rec := range *r.Recordings {
		var artist strings.Builder
		for _, ac := range rec.ArtistCredit {
			artist.WriteString(ac.Name + ac.Joinphrase)
		}
		votes := rec.Genres
		if len(votes) == 0 {
			// Tags are free-form, so they pass through the same rules.
			votes = rec.Tags
		}
		genres, styles := classify(votes)
		out = append(out, Candidate{
			Source: SourceMusicBrainz,
			Artist: strings.TrimSpace(artist.String()),
			Title:  rec.Title,
			Genres: genres,
			Styles: styles,
			Year:   mbYear(rec.FirstReleaseDate, maxYear),
		})
	}
	return out, nil
}

// classify sorts votes into broad genres and specific styles (see
// mbBroadGenres), each most-voted first and capitalised like Discogs's. A name
// with a count below mbMinVotes is dropped; one with no count is kept, after
// the counted ones.
func classify(votes []mbVote) (genres, styles []string) {
	count := func(v mbVote) int {
		if v.Count == nil {
			return 0
		}
		return *v.Count
	}
	votes = append([]mbVote(nil), votes...)
	sort.SliceStable(votes, func(i, j int) bool { return count(votes[i]) > count(votes[j]) })
	for _, v := range votes {
		name := strings.Join(strings.Fields(v.Name), " ")
		if name == "" || (v.Count != nil && *v.Count < mbMinVotes) {
			continue
		}
		if mbBroadGenres[strings.ToLower(name)] {
			genres = append(genres, titleWords(name))
		} else {
			styles = append(styles, titleWords(name))
		}
	}
	return genres, styles
}

// mbYear reads the year a date ("2015-03-02", "2015") starts with: exactly
// mbYearDigits ASCII digits, in mbMinYear..maxYear. Anything else is 0, unknown.
func mbYear(date string, maxYear int) int {
	digit := func(i int) bool { return i < len(date) && date[i] >= '0' && date[i] <= '9' }
	for i := 0; i < mbYearDigits; i++ {
		if !digit(i) {
			return 0
		}
	}
	if digit(mbYearDigits) {
		return 0
	}
	year, err := strconv.Atoi(date[:mbYearDigits])
	if err != nil || year < mbMinYear || year > maxYear {
		return 0
	}
	return year
}

// titleWords capitalises each word: MusicBrainz genres are lower case
// ("deep house"), while Discogs styles are "Deep House".
func titleWords(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}
