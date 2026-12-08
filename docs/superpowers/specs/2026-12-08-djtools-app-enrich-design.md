# djtools app: Enrich screen — design

The djtools app gets a third screen, Enrich, beside Prune and MP3 Rename. It runs the
whole `dj enrich` flow: look tracks up, show what was found, let the user tick the
tracks and pick a style, and write the tags. It replaces the review CSV for anyone
using the app: accepting a medium match is a tick, not a spreadsheet round trip.

The rules of `dj enrich` do not change (see `2026-11-09-dj-enrich-design.md`): what
is selected, how a match is scored, what may be written, and which files are refused.

## Goal

Filling in a review CSV in a spreadsheet, saving it and running the command again is
too many steps for a decision that is one click per track. The screen shows strong and
medium matches in one list and writes the ticked ones after one confirmation.

## Scope

In: an Enrich screen with inputs, lookups with progress, a list with a tick and a style
choice per track, a confirmed write, and a result. A Discogs token kept in the macOS
Keychain.

Out:
- The review CSV in the app. The command line keeps `--review`.
- MusicBrainz.
- Typing a genre that Discogs did not offer, and editing label or year by hand.
- A Keychain equivalent on Linux or Windows: there the token comes from
  `DISCOGS_TOKEN` only.

## Structure

| Unit | Where | Purpose | Depends on |
| --- | --- | --- | --- |
| lookup run | `internal/enrich` | Load the library, select, look up with the cache, check each entry against the write step; return the plan | existing `Select`, `BuildUpTo`, `Cached`, `EntryRefusal` |
| style choice | `internal/enrich` | Give an entry another of the styles its release offered | `Entry` |
| token store | `cmd/djtools-app` | Read, save and remove the token; Keychain on macOS, nothing elsewhere | — |
| `enrich_state` | `cmd/djtools-app` | The screen without its widgets: phases, ticks, chosen styles, counts | `internal/enrich` |
| `enrich_view`, `enrich_layout` | `cmd/djtools-app` | Widgets, background work, drawing | `enrich_state`, token store |

The split into state, view and layout files follows the Rename screen.

### Lookup run

The steps the command runs today in `lookupRun` (load the XML, `Select`, open the
cache, build the source, `BuildUpTo`, work out the refusals) move into one exported
function in `internal/enrich`. The command and the app both call it, so the steps
exist once. It takes the XML path, music folder, subfolder, fields, limit, cache path
and token, plus a progress callback, and returns the plan with its refusals. It
prints nothing: the command keeps its own output and exit codes.

The existing command tests must pass unchanged after this move.

### Style choice

An entry carries the style proposed (`New.Genre`) and the other styles of the same
release (`OtherStyles`). A new function returns the entry with another of those
styles as its genre, and refuses a value that is not among them. The app never sets
`New.Genre` itself.

## The screen

**Inputs**
- rekordbox XML and music folder: the same two settings the Prune screen uses.
- Subfolder (optional): only tracks under it.
- Fields: genre, label, year as tick boxes. Genre is ticked by default.
- Limit: default 50; 0 means no limit. It counts tracks with an update proposed, as
  `--limit` does.
- Token: a field and a Save button when no token is known; otherwise the word
  "saved" and a Remove button. When `DISCOGS_TOKEN` is set the screen says the token
  comes from the environment and shows no field.

**Look up**
- A button starts the lookups. While they run there is one progress line (tracks
  done, the track in hand) and a Stop button.
- Stop ends the lookups after the request in hand and shows what was found so far.
  The cache is saved either way.
- The cache is `enrich-cache.json` next to the XML, the command's default, so the
  app and the command share lookups.

**List**
- One row per entry: a tick box, artist and title, the old value and new value of
  each chosen field, the band, and the note when there is one (found only on an
  album; genre taken from another release).
- Strong rows start ticked. Medium rows start unticked.
- An entry whose file the write step would refuse has no tick box and shows the
  reason.
- Every style the release offered is a button under the row, in the order Discogs
  gave them; the one chosen is the genre that is written. A row with one style
  has no buttons. (First built as one button that moved to the next style; changed
  on 2026-12-08: the choice was easy to miss, and the styles were not all in view.)
- Play on a row plays its file, so the track can be heard before a style is
  chosen: one file at a time, with a button to skip 30 seconds ahead. macOS only
  (AVAudioPlayer through cgo); elsewhere there is no Play button. Playing only
  reads the file, and stops when the row leaves the list or a write starts.
- Above the list: counts of strong, medium, skipped, failed and refused. Skipped and
  failed tracks are not rows; a toggle shows them as a plain list with their
  reasons.

**Write**
- A button "Write tags to N files", N being the ticked rows. It is disabled at 0.
- A confirmation dialog names the count, and how many of those are medium matches.
- Writing shows progress and a Stop button, which stops before the next file.
- Afterwards: written and failed counts, each failure with its reason, and the line
  that tags must be reloaded in rekordbox. Written rows leave the list; failed and
  unticked rows stay.

**Changing an input** (XML, folder, subfolder, fields, limit) discards the list, as
the Rename screen discards its preview.

## Token

- Order: `DISCOGS_TOKEN` when set, otherwise the Keychain.
- The token is stored as a generic password under a service name for the app. It is
  never written to the app's config file, a report, a log, an error message or the
  screen. The field is cleared once saved.
- The token must not be passed to another process on its command line, where other
  processes can read it.
- A token Discogs rejects: the screen says so and offers the field again. The
  rejected token stays in the Keychain until replaced or removed.
- No token: the Look up button is disabled and the screen says a token is needed.

## Safety

- The app writes through `ApplyContext`, the same write step as the command: each
  file is checked again just before it is written, and a file that changed since it
  was read is refused.
- Only ticked rows are written, and only after the confirmation.
- The lookups and the writing run off the UI thread; a panic in either becomes an
  error on the screen, as in the other two screens.
- Everything shown that comes from a tag, a source or a file name goes through the
  same cleaning the command applies before printing.

## Error handling

- XML missing or unreadable, music folder missing: an error on the screen, no
  lookups.
- No track of the library under the music folder: said on the screen, with the
  folder's real path.
- Discogs throttling through every retry, or five lookups failing in a row: the run
  stops, what was found is shown, and the screen says why.
- Cache cannot be written: the run stops and says so.
- A write failure is listed for that file and the rest go on.

## Testing

- `enrich_state`: table-driven tests of the phases, default ticks, style choice,
  counts, the write list, and what is discarded when an input changes. They use the
  package's constants and types, not repeated literals.
- Lookup run: tests with the fake source and temporary MP3 files. The existing
  command tests pass unchanged.
- Style choice: an offered style is taken, any other value is refused.
- Token store: behind a small interface; tests use one held in memory. No test
  touches the real Keychain.
- No live Discogs calls and no real music files in any test.

## Build order (thin vertical slices)

1. Lookup run extracted in `internal/enrich`; the command uses it.
2. Style choice.
3. `enrich_state` with tests.
4. The screen with the token from `DISCOGS_TOKEN` only: inputs, look up, list.
5. Write, confirmation and result.
6. Token store and the token field.

## Unconfirmed

- (Settled 2026-12-08: no library. The app already links macOS frameworks through
  cgo for the Dock icon, so the token store calls the Security framework itself:
  a generic password with the service name "djtools: Discogs token". It builds;
  saving, reading and removing a real Keychain item has not been tried.)
- Whether macOS asks again for access to the Keychain item after the app is
  rebuilt: access is tied to the app's signature, and the build is signed ad hoc.
- Whether the list stays responsive with several hundred rows (limit 0). The Prune
  list is the reference; to check when the list is built.
- How the screen looks in the light and dark themes: checked by running the app,
  not by tests.
