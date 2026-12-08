# dj enrich — design

`dj enrich` fills in genre, label and year for tracks in the rekordbox library, using
Discogs and, when asked with `--musicbrainz`, MusicBrainz as a fallback. It writes ID3
tags to the MP3 files. It never writes to `rekordbox.xml`, and it never touches key or
BPM (rekordbox analyses those).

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
| `apply` | Writes ID3 tags: reads with `bogem/id3v2`, and writes the tag's bytes itself, every other frame copied as it was | `plan` |
| `command` | Flags and orchestration | all |

## Data flow

1. **Select** tracks whose genre is empty, `Dance`, `Other` or `Music`, or whose label
   or year is missing; with `--fields`, only the chosen fields count. Narrow with
   `--folder` / `--limit`.
2. **Look up** by artist and title from the file's tags, falling back to the XML fields.
   Order: cache, then Discogs. Discogs is searched for masters first and for releases
   only when the masters have no usable match: a master carries the original's label
   and year, a release is any one pressing. The artist is searched without its
   featuring credit (`Daft Punk feat. Pharrell Williams` finds nothing, `Daft Punk`
   does), and then, if that finds nothing usable, as the first of several artists
   alone. The title is searched as tagged, without featuring credits, and then, if that
   finds nothing usable, without its bracketed parts (`(Original Mix)`, `(… Remix)`).
   One track takes up to eight Discogs requests. With `--musicbrainz`, MusicBrainz is
   asked next when Discogs has no usable match; it is not asked by default.
3. **Score** the best candidate, against the artist and title as tagged. Artist names
   are compared without connective words (`and`, `&`, `feat`, `the` and the like).
   Among equally good candidates, a release that is the track itself (the single, whose
   title is the track's) goes before any album or compilation the track is on. Then
   those few people own are set aside (less than a tenth of the most owned), then the
   earliest year wins. Strong: marked to apply. Medium: written to the review CSV.
   Weak: skipped.
   - A track found only on an album gets that album's styles, which describe the whole
     album: it is never strong, and goes to the review CSV with a note naming the
     album.
   - When the chosen release has no styles, the genre is taken from the next candidate
     as good (another single when the chosen one is a single): that too is never
     strong, and the note says where the genre is from. Label and year are never
     borrowed.
   - A title with a bracket that names another version (`(Seeb Remix)`, `(… Version)`;
     not `(Original Mix)`, `(Radio Edit)`, `(Club Mix)` and the like) is matched only
     by a release titled as that version. When only the original is found the track is
     skipped, with a line naming the bracket and the original: nothing is proposed, not
     even for review.
4. **Show** a table of old vs new genre, label and year, in the aligned style of
   `dj rename`, with the other styles the release offered beside the genre and the
   note of any row that has one.
5. **Write** the strong matches after one confirmation. Medium matches are never
   written in this run: with `--review <csv>` they are written to that file, before
   anything is asked. Each entry is first checked the way the write step will check it
   (file, tag layout, values, unchanged since it was read); what would be refused is
   listed under `WOULD NOT BE WRITTEN` in the dry run and the real run alike, and is
   not written.
6. **Apply a review.** When the `--review` file exists the run looks nothing up (no
   token, no cache): it reads the rows marked `accept`, holds each to the music
   folder, to the library as it is now and to the write rules, shows what it will
   write with every edited row marked, and writes after a confirmation. When a
   row's values were changed in the file, that confirmation is the number of such
   rows, typed; `--yes` does not skip it and `y` does not answer it. The file
   is not changed or removed, and is used up once applied.

## Write rules

- **Genre:** write the first Discogs style of the release that is the track, when
  there is one (the single, not the album). With no style, use the broad genre only if
  it is more specific than the current value. Replace only empty, `Dance`, `Other`,
  `Music`. Any other existing genre is never overwritten.
- **Album-only and borrowed genres** are never written without review: the genre of a
  track found only on an album, and a genre taken from another candidate because the
  chosen release has no styles (see Data flow, step 3).
- **Label, year:** written only when the field is empty. Existing values are kept.
- **Remixes and other versions:** a remix or other version is only enriched from a
  release of that same version. When only the original is found, nothing is written
  and nothing is proposed for review: the track is skipped (see Data flow, step 3).
- Nothing else is changed.

## Flags

`--dry-run`, `--yes`, `--folder`, `--limit`, `--review <csv>`, `--cache <file>`,
`--musicbrainz`, `--verbose`, `--fields`, following the conventions of `dj prune` and `dj rename`. `--cache` is the lookup cache; when it is
not given the cache is `enrich-cache.json` next to the `--xml` file, so a rerun from any
directory reuses it. Discogs token from `DISCOGS_TOKEN`; never stored in the repo or a
config file, and not read at all when a review file is applied.

- `--dry-run`: never writes a tag and never writes a review file. With a `--review`
  file that exists it shows the rows that would be written and stops.
- `--review <csv>` (no default name): when the file does not exist, the medium matches
  are written to it and it is never written over; when it exists, it is applied and
  nothing is looked up (Data flow, step 6). `--folder` and `--limit` then do nothing.
- `--yes`: skips the yes-or-no confirmation. A review file with edited rows is
  confirmed another way, which `--yes` does not skip: the number of edited rows must
  be typed.
- `--limit N`: stop once N tracks have an update proposed (strong or medium). A
  track that is already complete in its file, or that is skipped or fails, does not
  count. The library goes on calling a track generic after its file was written,
  until rekordbox reloads the tags, and a track with no match stays unmatched: if
  those counted, every limited run would see the same tracks. Below 0 is a usage
  error.

- `--musicbrainz`: also ask MusicBrainz when Discogs has no usable match. Off by
  default: in the first real run (2026-11-30) its recording search returned no genres
  and no tags, so it supplies only a year, and it took 11 to 20 seconds and more to
  answer each request. A MusicBrainz that stays throttled, or fails two lookups in a
  row, is not asked again in that run; the run goes on with Discogs.
- `--fields`: which of `genre`, `label` and `year` the run works on, as a
  comma-separated list; the default is all three. The choice decides both which tracks
  are selected (only those where a chosen field is generic or missing) and what is
  proposed (only values for the chosen fields; another field is left alone even when
  empty). `--fields genre` is the run to start with: of the library's 8,648 MP3s, 7,489
  lack one of the three (6,470 lack a label), but only 3,669 have a generic genre, and
  the genre is what matters first. The table shows only the columns of the chosen
  fields, and the first line of output names them. An unknown or empty name is a usage
  error.
- `--verbose`: print a progress line on stderr for every track. Without it there is
  one line for each track that is looked up, and tracks that needed no lookup are only
  counted. The table and the totals go to stdout either way.

## Error handling

- Missing token: stop before any lookup with a clear message. No token is needed, or
  read, to apply a review file.
- A `--review` file that cannot be written (it appeared meanwhile, its folder is not
  there): stop before any tag is written. The folder is checked before the lookups.
- A `--review` file that cannot be read as one: stop. A row of it that cannot be used
  (unknown decision, changed plan columns, outside the music folder, not in the
  library, against the write rules as the library is now) is listed with its row
  number and not applied; the other rows go on.
- Declined or unanswered confirmation: nothing is written. An answer counts only
  when Enter ends it. At a terminal (macOS, Linux), what was typed before the
  question is discarded first.
- A medium match that cannot go in the review file, and a file left beside the
  review file, are listed and make the exit code `2`.
- The library has tracks and none is under `--music` (a folder reached through a
  link, say): said on stderr, with the folder's real path. Paths are compared as
  text and links are not followed.
- Everything printed that comes from a tag, a source, a file name or the review file
  has its control characters replaced by spaces and its invisible and
  direction-changing characters (Unicode Cf, Zl, Zp) by U+FFFD.
- Ctrl-C during the lookups stops them and saves the cache; during the writing it
  stops before the next file, and the file in hand is finished. A second Ctrl-C does
  not kill the process while files are written.
- HTTP 429 / rate limit: honour `Retry-After` and retry a few times. If Discogs is
  still throttling after that, the track is listed as "lookup failed" and the run
  stops there (exit `1`), with what it found shown and the lookups so far cached: more
  requests would only be refused. Five lookups failing in a row, for any reason, stop
  the run the same way. A MusicBrainz that stays throttled is switched off for the
  rest of the run instead, and the run goes on. Discogs is limited to 60 requests per
  minute (about an hour for the full set; cached afterwards).
- Network/API errors are never cached; successes and "no match" are. A rerun retries
  only failures.
- The cache is saved every 25 new lookups and when the run ends, a run stopped by
  Ctrl-C included, so that run loses no completed lookup. A run that is killed (a
  second Ctrl-C during the lookups, or any other kill) loses the lookups since the
  last save, 25 at most.
- Tag write failures are reported per file and are not fatal to the batch.
- If a file's tags changed since the plan was built, skip it and report it.
- A file or tag whose layout is not certain is refused, listed with the reason before
  anything is asked, and left as it is (see the plan, "Task 10 as built").
- Exit codes: `0` success; `1` stopped (declined, interrupted, usage error, missing
  token, unreadable XML or review file); `2` partial failure (a lookup or a write
  failed, a strong match's file was refused, or a marked review row could not be
  used, a medium match could not go in the review file). When both apply, `1` wins.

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

- (Confirmed 2026-11-30 against live responses: the Discogs search response fields for
  styles, label and year, and the MusicBrainz recording search response, which carries
  no genres and no tags.)
- Strong/medium/weak threshold values: to tune against real data from a dry run.
- MusicBrainz request limits (believed 1 request per second, descriptive User-Agent
  required): to verify.
