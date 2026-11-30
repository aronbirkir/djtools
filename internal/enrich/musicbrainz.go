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
)

// mbCacheVersion is MusicBrainz's own cache version (see Versioned). Raise it
// when the query or what parseMusicBrainz makes of a response changes, so that
// only the MusicBrainz entries are looked up again.
const mbCacheVersion = 1

// luceneSpecial holds the characters the Lucene query syntax gives a meaning
// to. Each is escaped with a backslash, inside a quoted phrase too.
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
	m := &MusicBrainz{BaseURL: baseURL, fetcher: newFetcher(mbInterval, mbRetryWait)}
	m.RetryFactor = mbRetryFactor
	return m
}

func (m *MusicBrainz) Name() string { return SourceMusicBrainz }

func (m *MusicBrainz) CacheVersion() int { return mbCacheVersion }

// Lookup searches for q. With no artist or no title there is nothing to search
// for: that is a no-match, and no request is made.
func (m *MusicBrainz) Lookup(ctx context.Context, q Query) ([]Candidate, error) {
	if strings.TrimSpace(q.Artist) == "" || strings.TrimSpace(q.Title) == "" {
		return nil, nil
	}
	v := url.Values{
		mbParamQuery:  {luceneQuery(q)},
		mbParamFormat: {mbFormatJSON},
		mbParamLimit:  {mbLimit},
	}
	body, err := m.get(ctx, m.BaseURL+recordingPath+"?"+v.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("musicbrainz: %w", err)
	}
	return parseMusicBrainz(body)
}

// luceneQuery asks for recordings with this title by this artist, each as a
// quoted phrase.
func luceneQuery(q Query) string {
	return fmt.Sprintf(`%s:"%s" AND %s:"%s"`, mbFieldRecording, lucene(q.Title), mbFieldArtist, lucene(q.Artist))
}

// lucene escapes s for use in a query, so that nothing in a tag can close the
// phrase it sits in or be read as query syntax.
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

// mbRecording is one search hit. The response shape (recordings[] with title,
// artist-credit[], first-release-date and genres[]) is taken from the
// MusicBrainz documentation as recalled when this was planned; it is
// unconfirmed against a live response. If genres turn out to be absent from
// search results, MusicBrainz supplies only the year.
type mbRecording struct {
	Title        string `json:"title"`
	ArtistCredit []struct {
		Name       string `json:"name"`
		Joinphrase string `json:"joinphrase"`
	} `json:"artist-credit"`
	FirstReleaseDate string `json:"first-release-date"`
	Genres           []struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	} `json:"genres"`
}

// parseMusicBrainz reads a search response. An empty recordings array is a
// no-match; a body with no recordings array at all (an error object, say) is an
// error, so it is never cached as one. MusicBrainz knows no label for a
// recording, so candidates carry none.
func parseMusicBrainz(body []byte) ([]Candidate, error) {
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
		year := 0
		if len(rec.FirstReleaseDate) >= 4 {
			year, _ = strconv.Atoi(rec.FirstReleaseDate[:4])
		}
		// The genre most people voted for comes first.
		sort.SliceStable(rec.Genres, func(i, j int) bool { return rec.Genres[i].Count > rec.Genres[j].Count })
		var styles []string
		for _, g := range rec.Genres {
			styles = append(styles, titleWords(g.Name))
		}
		out = append(out, Candidate{
			Source: SourceMusicBrainz,
			Artist: strings.TrimSpace(artist.String()),
			Title:  rec.Title,
			Styles: styles,
			Year:   year,
		})
	}
	return out, nil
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
