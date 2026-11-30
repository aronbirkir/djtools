# dj enrich — design

`dj enrich` fills in genre, label and year for tracks in the rekordbox library, using
Discogs (primary) and MusicBrainz (fallback). It writes ID3 tags to the MP3 files. It
never writes to `rekordbox.xml`, and it never touches key or BPM (rekordbox analyses
those).

## Goal

The library has about 3,250 tracks with a generic or missing genre: 1,798 empty, 781
`Dance`, 415 `Other`, 257 `Music` (counts from the prune spec). Replace those with
specific genres (`Deep House`, `Techno`), and fill missing label and year, but only
where the match is confident.

## Prior art

- **mp3-enricher** (little-big-data): per-album, guesses `Artist - Album` from folder
  names, fuzzy-matches Discogs (threshold 85), stages results in SQLite, previews with
  `write --dry-run`, sends unmatched albums to a CSV review queue. We take the staged
  scan → review → write flow. We do not take its album/folder-name matching: this
  collection is loose tracks.
- **Beets**: sources are plugins behind one interface; matching is a weighted distance
  with strong / medium / none bands; medium matches are suggested for confirmation. We
  take the source interface and the three confidence bands.

## Scope

In: genre, label, year. Tracks selected from `rekordbox.xml`. Discogs and MusicBrainz
sources. Tag writes to MP3.

Out: key, BPM, album art, title/artist correction, Beatport (no open API; a later
`Source` implementation can add it), interactive per-track prompts, writing to
`rekordbox.xml`.

Tags are written to files, not to rekordbox. The user refreshes tags in rekordbox
afterwards to see the new values.

## Structure

New package `internal/enrich`, laid out like `internal/rename` and `internal/prune`.
(The wiring in `cmd/dj/main.go` and the safe-write approach in `internal/rename/apply.go`
are to be confirmed against those files when writing the plan.)

| Unit | Purpose | Depends on |
| --- | --- | --- |
| `select` | Picks tracks needing work from the rekordbox XML | existing XML layer |
| `Source` interface | `Lookup(artist, title)` returns candidates with genre, styles, label, year | — |
| `discogs`, `musicbrainz` | `Source` implementations | `Source` |
| `match` | Scores a candidate: strong / medium / weak | — |
| `cache` | Local file keyed by source and normalized artist+title, holding the parsed candidates under a format version stamp; a file with another version is discarded | — |
| `plan`, `review` | Old-vs-new table; review CSV read/write | `match`, `cache` |
| `apply` | Writes ID3 tags with `bogem/id3v2` | `plan` |
| `command` | Flags and orchestration | all |

## Data flow

1. **Select** tracks whose genre is empty, `Dance`, `Other` or `Music`, or whose label
   or year is missing. Narrow with `--folder` / `--limit`.
2. **Look up** by artist and title from the file's tags, falling back to the XML fields.
   Order: cache, then Discogs, then MusicBrainz if Discogs has no usable match.
3. **Score** the best candidate. Strong: marked to apply. Medium: written to the review
   CSV. Weak: skipped.
4. **Show** a table of old vs new genre, label and year, in the aligned style of
   `dj rename`.
5. **Apply** after confirmation, or after the user accepts rows in the review CSV.

## Write rules

- **Genre:** write the first Discogs style. With no style, use the broad genre only if
  it is more specific than the current value. Replace only empty, `Dance`, `Other`,
  `Music`. Any other existing genre is never overwritten.
- **Label, year:** written only when the field is empty. Existing values are kept.
- Nothing else is changed.

## Flags

`--dry-run`, `--yes`, `--folder`, `--limit`, `--review <csv>`, `--cache <file>`, following
the conventions of `dj prune` and `dj rename`. `--cache` is the lookup cache; when it is
not given the cache is `enrich-cache.json` next to the `--xml` file, so a rerun from any
directory reuses it. Discogs token from `DISCOGS_TOKEN`; never stored in the repo or a
config file.

## Error handling

- Missing token: stop before any lookup with a clear message.
- HTTP 429 / rate limit: honour `Retry-After`, retry a few times, then mark the track
  "lookup failed" and continue. Discogs is limited to 60 requests per minute (about an
  hour for the full set; cached afterwards).
- Network/API errors are never cached; successes and "no match" are. A rerun retries
  only failures.
- Cache is saved as results arrive, so an interrupted run loses no completed lookups.
- Tag write failures are reported per file and are not fatal to the batch.
- If a file's tags changed since the plan was built, skip it and report it.
- Exit codes: `0` success, `1` stopped, `2` partial failure.

## Testing

- `match` and `select`: table-driven pure-function tests, including loose titles,
  missing artists, remix and feat. suffixes.
- Sources: recorded JSON fixtures served by `httptest`; no live calls in the default
  suite. An opt-in test (enabled by an environment variable) may hit the real API.
- `apply`: temporary MP3 copies; generic genres replaced, empty fields filled, existing
  values kept.
- Tests use the production constants (generic-genre set, tag keys), not repeated
  literals.
- Prune and rename tests must keep passing after every slice.

## Build order (thin vertical slices)

1. `select`, `match`, `Source` with a fake source.
2. Discogs source and cache.
3. Plan table and `--dry-run` command.
4. Review CSV, then `apply`.
5. MusicBrainz fallback.

## Unconfirmed

- Exact Discogs search parameters for track-level lookup and the response fields for
  styles, label and year: to verify against the API docs during planning.
- Strong/medium/weak threshold values: to tune against real data from a dry run.
- MusicBrainz request limits (believed 1 request per second, descriptive User-Agent
  required): to verify.
