# djtools

CLI tools for maintaining a rekordbox-backed DJ collection. The examples assume a
collection folder holding `rekordbox.xml` and a `music/` folder; this repo holds only
code.

```
dj prune       remove files from the music folder that are no longer in the rekordbox library
dj rename      rename MP3 files from their ID3 tags
dj enrich      fill missing or generic genre, missing label and year from Discogs
```

Planned:

```
dj playlist    generate playlists from criteria (genre, BPM, key, energy)
```

No tool in this repo ever writes to `rekordbox.xml`. The XML is read-only input; problems
found in it are reported for you to fix inside rekordbox.

## Usage

Build from this repo — the module is local, so `go install <path>@latest` will not
work:

```sh
cd ~/dev/experiment/go/djtools
go install ./cmd/dj          # -> $(go env GOPATH)/bin/dj
```

`$(go env GOPATH)/bin` is not on `PATH` by default. Either add it:

```sh
export PATH="$PATH:$(go env GOPATH)/bin"
```

or call the binary by its full path. Then run from the collection directory, so the
default `--xml` and `--music` values resolve:

```sh
cd /path/to/collection
dj prune --dry-run                        # scan and report, change nothing
dj prune --dry-run --report /tmp/p.txt    # plus full lists to grep
dj prune --dry-run --list                 # every orphan path, to eyeball or grep
dj prune                                  # summary, confirm, move to Trash
```

Flags:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--xml` | `rekordbox.xml` | rekordbox XML export |
| `--music` | `music` | folder to prune |
| `--ext` | `.mp3,.wav,.aiff,.flac,.m4a` | audio extensions |
| `--dry-run` | off | scan and report, never trash |
| `--yes` | off | skip the confirmation prompt |
| `--force` | off | proceed despite abort-level findings |
| `--max-orphan-pct` | `60` | abort above this orphan share |
| `--list` | off | print every orphan path |
| `--report` | none | write full lists to a file |
| `--keep-empty-dirs` | off | leave emptied directories in place |

Exit codes: `0` success, `1` stopped (guard abort, declined, or usage error),
`2` files were trashed but some batches failed. If rekordbox.xml is rewritten
while the confirmation prompt is open, the run stops with exit `1`, moving nothing.

### Platform support

Pruning runs on macOS. The XML parsing and planning logic is portable and the binary
compiles for Windows and Linux, but both refuse at startup: file identity needs
platform-specific syscalls and there is no verified trash mechanism there. Since this
collection's Windows machine is retired, an untested deletion path was left unwritten
rather than shipped unverified.

### Re-running after trimming more tracks

1. Remove tracks from the rekordbox library.
2. Export the collection to `rekordbox.xml` in your collection folder.
3. `cd /path/to/collection && dj prune`.

The tool holds no state between runs, so it is safe to run as often as you like.
Every run recomputes from the current XML and the current disk. If a run fails
part way through, just run it again.

### Recovering a mistake

Files go to the macOS Trash rather than being unlinked, so nothing is destroyed
outright — but **Finder's "Put Back" does not work on them.** Put Back requires
Finder to have recorded the original location, and `/usr/bin/trash` does not do
that. This was claimed here before it was tested; it is not true.

To restore, use `tools/restore-from-trash.py`, which reconstructs each file's
original folder from the rekordbox exports and any saved `--report` file:

```sh
# list what the run moved (adjust the window to when you ran it)
find ~/.Trash -maxdepth 1 -newerct '2026-08-28 22:20:00' \
     ! -newerct '2026-08-28 22:35:00' > /tmp/trashed.txt

tools/restore-from-trash.py --trash-list /tmp/trashed.txt            # dry run
tools/restore-from-trash.py --trash-list /tmp/trashed.txt --apply    # restore
```

Restoring a file that is still absent from your rekordbox library means the next
run will trash it again. Add it back to the library first, or hold off on
pruning until you have decided.

**Save a report every run.** `--report` is what makes restoration precise:

```sh
dj prune --report prune-$(date +%Y%m%d-%H%M).txt
```

## dj rename

Renames the `.mp3` files directly inside a folder from their ID3 tags. It works the
same way as MP3 Renamer: `track01.mp3` becomes `123 04A Daft Punk - One More Time.mp3`.

```sh
dj rename --dry-run ~/Downloads/new-music          # preview, change nothing
dj rename ~/Downloads/new-music                    # preview, confirm, rename
dj rename --pattern '{artist} - {title}' --yes .   # custom pattern, no prompt
```

| Token | ID3 frame | Notes |
| --- | --- | --- |
| `{artist}` | TPE1 | Title Case |
| `{title}` | TIT2 | Title Case |
| `{bpm}` | TBPM | |
| `{key}` | TKEY | |

`{bpm:03}` zero-pads the value to at least 3 characters. The default pattern is
`{bpm:03} {key:03} {artist} - {title}`, and `.mp3` is added automatically.

Differences from MP3 Renamer:

- Title Case no longer capitalises after an apostrophe: `It's`, not `It'S`.
- It never overwrites a file. A file is skipped and listed if its new name is shared
  with another file, or is already taken in the folder.
- On volumes without atomic no-overwrite renames, such as exFAT USB sticks, each file
  is checked just before it is renamed.
- `/` and `:` in tags are replaced with `-`, so `AC/DC` no longer breaks the rename.
- A file missing a tag that the pattern uses is skipped, rather than being renamed to
  ` - .mp3`.
- Every occurrence of a token is filled. An unknown token such as `{album}` is an
  error.

Exit codes: `0` success, `1` stopped (declined, usage error or bad pattern), `2` some
renames failed.

Renaming files that rekordbox already knows makes them show as missing in rekordbox,
and the next `dj prune` will treat the renamed files as orphans. Relocate them in
rekordbox and re-export before pruning.

## dj enrich

Fills in the genre, label and year of the MP3 files of the tracks in `rekordbox.xml`,
from Discogs: a genre that is empty or generic (`Dance`, `Other`, `Music`) is replaced
by the first Discogs style of the release (`Deep House`), and a missing label or year
is filled in. It writes ID3 tags to the MP3 files and nothing else.

What it never does:

- It never writes `rekordbox.xml`. After a run, **reload the tags of the changed tracks
  in rekordbox** to see the new values there.
- It never touches key or BPM, or any tag other than genre, label and year. Every
  other frame of the tag, artwork included, is copied byte for byte.
- It never replaces a specific genre, or a label or year that is there, whether the
  value is in the file or only in the rekordbox library.
- It never writes a tag without showing first what it will write, and it never writes
  a medium match that has not been through the review file.

Lookups need a free personal Discogs token (discogs.com/settings/developers) in the
environment variable `DISCOGS_TOKEN`. It is read from the environment only, and never
printed or stored. Applying a filled-in review file looks nothing up and needs no
token.

### The recommended sequence

```sh
cd /path/to/collection
export DISCOGS_TOKEN=...                                  # never commit this

# 1. A small dry run: genres only, stopping at 50 tracks with an update. No tag
#    and no review file is written; the lookups are saved in the cache next to
#    the XML.
dj enrich --dry-run --fields genre --limit 50

# 2. Read the table: the matches, and the files under WOULD NOT BE WRITTEN.

# 3. The real run. The medium matches go to review.csv; the strong ones are
#    written after you answer the prompt.
dj enrich --fields genre --limit 50 --review review.csv

# 4. Open review.csv in a spreadsheet. Put "accept" (or "skip") in the decision
#    column. A new_ value may be changed, or blanked to leave that field alone.
#    Save it as CSV.

# 5. See what the filled-in file would write, then write it.
dj enrich --fields genre --dry-run --review review.csv
dj enrich --fields genre --review review.csv
```

Then widen it: drop `--limit`, then drop `--fields genre` for labels and years. Use a
new review file name for each round.

A dry run writes no tag and no review file. It does write the lookup cache
(`enrich-cache.json` next to the XML, or where `--cache` says), and for a moment a
small file beside it to check the folder can be written to. Applying a review file,
dry run or not, writes neither.

Do not type ahead while the lookups run. On macOS and Linux what was typed at the
terminal before a question is thrown away, so it cannot answer the question; elsewhere
it is not, and input piped in is always read as it is. An answer counts only once
Enter ends it.

Matches come in three bands. **Strong** ones are written after one confirmation
(`Write tags to N files? [y/N]`; anything but `y` or `yes` writes nothing). **Medium**
ones are only ever written from a review file. That includes every track that was
found only on an album or a compilation, and every genre borrowed from another
release, however well they score. **Weak** ones are skipped and listed with the
reason.

### The review file

`--review <file>` does one of two things, by whether the file exists:

- **It does not exist:** the run looks tracks up as usual, writes the medium matches to
  the file before it asks anything, and then offers to write the strong ones. A file
  that is there is never written over.
- **It exists:** nothing is looked up. The rows marked `accept` are checked again
  against the files and the rekordbox library as they are now, shown as a table of
  current value → new value, and written after a confirmation.

A row whose `new_` values are not the ones that were proposed is marked `EDITED` in
that table, with the proposal beside the value, and one whose genre is none of the
styles the release offered is marked `!! GENRE NOT ON OFFER`. When there is such a
row the question is not a yes-or-no one: you type the number of edited rows (the
question says which number) to write, and anything else, `y` included, writes
nothing. `--yes` does not answer it. A column that moved in the spreadsheet shows up
as edited rows, so read the table before answering.

"Given a genre in rekordbox since" is judged from `rekordbox.xml`: export the
collection again before applying a review file, or the check sees the library as it
was at the last export.

A medium match whose file is listed under `WOULD NOT BE WRITTEN` still goes to the
review file, and the run says how many such rows there are. The row can be applied
once the cause is fixed, as long as the file's content and modification time have not
changed (making a read-only file writable changes neither).

Once applied, a review file is used up: its rows describe the files as they were
before, and applying it again writes nothing. It is never changed or removed. It holds
the whole paths of your music, so keep it out of anything you share.

### What is refused, and why that is safe

A refusal costs one file its enrichment; a wrong write could cost the file. So
anything uncertain is refused, the file is left exactly as it was, and the reason is
listed. The dry run and the real run both show these under `WOULD NOT BE WRITTEN`
before anything is asked:

- a file that is read-only or locked, a symbolic link, or not an MP3 inside;
- a tag the tool cannot be sure it reads the way other programs do: ID3v2.2,
  unsynchronisation, an extended header, a tag that does not parse whole, frame sizes
  that can be read two ways, flags on the frames it would replace;
- a file that changed after it was looked up (rekordbox or anything else wrote to
  it): run again;
- a value that is not fit to write: control or invisible characters, a year that is
  not four digits, a genre that a reader would take for a number.

From a review file, a row is also not applied when its file is outside `--music` or
no longer in the library, when the track has since been given a genre, label or year
in rekordbox, when the row's `plan_` columns were changed, or when its decision is
not one of `accept`, `yes`, `y`, `skip`, `no`, `n` or empty. Such rows are listed with
their row number, and the other rows still go through.

A file is written by making the new file beside the old one, checking it byte for
byte, and renaming it over the old one, so a file is always either the old one or the
new one, whole.

Because the file is replaced, not edited in place, an enriched file does not keep:

- its modification time and its creation time (on macOS every enriched file shows a
  new creation date);
- its extended attributes: Finder tags and comments, the "where from" of a download;
- its owner and its access control list (the permission bits are kept);
- its hard links: another name for the old file keeps the old content.

Ctrl-C during the writing stops before the next file. It cannot interrupt the file in
hand, and a second Ctrl-C does not kill the run there. So a write that hangs, on a
network volume say, has to be ended with `kill`. That is safe: the music file is
intact, and a file named `<name>.<number>.dj-enrich.tmp` may be left beside it, as
after a power cut. Delete it; nothing looks for it.

Ctrl-C during the lookups stops them and saves the cache. A second Ctrl-C then kills
the run at once, and can lose the lookups since the last save, 25 at most.

Windows is untested. The code builds there, and a write is expected to fail and
leave the file as it was (the old file is still open when the new one is renamed
over it, which Windows does not allow), with the failure listed. Nothing there throws
away typed-ahead input either.

### Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `--xml` | `rekordbox.xml` | rekordbox XML export (read, never written) |
| `--music` | `music` | music folder |
| `--fields` | `genre,label,year` | the fields to work on; `--fields genre` for genres alone |
| `--folder` | none | only tracks under this folder |
| `--limit` | `0` | stop once this many tracks have an update proposed; tracks that are already complete or have no usable match do not count (0 = no limit; a negative number is an error) |
| `--dry-run` | off | show what would be written; write no tag and no review file |
| `--review` | none | review CSV: written when it does not exist, applied when it does |
| `--yes` | off | skip the yes-or-no prompt (edited review rows are still asked about) |
| `--musicbrainz` | off | also ask MusicBrainz when Discogs has no usable match |
| `--cache` | `enrich-cache.json` next to the `--xml` file | lookup cache |
| `--verbose` | off | a progress line for every track and every file |

`--folder` and `--limit` choose the tracks to look up; a review file is applied whole.

`--music` must name the music folder the way rekordbox does. Paths are compared as
text, without regard to case, and links are not followed: if the folder is reached
through a symbolic link and the XML has the real path, no track matches, and the run
says so and names the real path.

MusicBrainz is opt-in: its search supplies only a year, no genre and no label, and it
is slow. Discogs alone is the default.

Lookups are cached in `enrich-cache.json` next to the XML (or where `--cache` says),
so a rerun asks Discogs only for the tracks it has not looked up yet, and a run
stopped with one Ctrl-C keeps every lookup it made. The first full run is slow, because Discogs allows 60
requests a minute and one track can take several.

Exit codes: `0` success; `1` stopped (declined, Ctrl-C, usage error, missing token,
unreadable XML or review file); `2` something did not go through (a lookup or a write
failed, a strong match's file was refused, a marked review row could not be used, a
medium match could not go in the review file, or a file was left beside it).

## Desktop app

`cmd/djtools-app` is a Gio desktop app with the same look as MP3 Renamer. Its first
tool, **Rekordbox Prune**, is `dj prune` with a window: pick the export and the music
folder, scan, read the findings and orphan list, and confirm. It runs the same checks
as the CLI (the shared `prune.Scan` / `prune.Apply`), so nothing the CLI would refuse
can be trashed from the app.

The second tool, **MP3 Rename**, is `dj rename` with a window. It works the same way
as MP3 Renamer: pick a folder, adjust the pattern, check the preview (with a Skipped
tab listing what was left alone and why), and confirm. Its folder and pattern are
remembered separately from the prune settings.

The third tool, **Enrich**, is `dj enrich` with a window, without the review file.
Press Look up, read the list, tick the tracks to write, and confirm:

- **What it works on:** the export and the music folder set on the Rekordbox Prune
  screen, an optional folder inside the music folder, and the fields ticked (genre
  by default). "Stop at" counts tracks with an update proposed, as `--limit` does.
- **The list:** strong matches start ticked, medium ones do not. When Discogs
  offered more than one style for the release, each is a button under the row:
  the one chosen is what gets written, and nothing else can be chosen. A row whose
  file would be refused says why and cannot be ticked. The Not matched tab lists
  the skipped tracks and the failed lookups with their reasons.
- **Listening:** Play on a row plays its file (macOS only), one at a time; the
  `+30s` button beside it skips ahead, past an intro. Playing only reads the file.
- **Writing:** the ticked rows are written after a confirmation, through the same
  write step and the same checks as the CLI. Written rows leave the list. rekordbox
  is not changed: reload the tags there to see the new values.
- **The token:** `DISCOGS_TOKEN` when the app is started with it set. Otherwise
  paste the token once on the screen; it is kept in the macOS Keychain (the item
  "djtools: Discogs token"), never in the config file. On other systems only the
  variable works.
- **The cache:** the app and `dj enrich` share `enrich-cache.json` next to the XML,
  so a lookup done by one is not repeated by the other.

```sh
make run      # run from source
make macos    # dist/macos/djtools.app (universal)
```

Differences from the CLI:

- The defaults are rekordbox's own export location,
  `~/Library/Pioneer/rekordbox/rekordbox.xml`, and `~/Music/rekordbox`. After the
  first run it uses whatever you last chose.
- An overridable finding (the CLI's `--force`) needs the "I understand" checkbox.
  It is never offered when the music folder is `~/Music` or a folder containing it.
- Every real run saves a report to
  `~/Library/Application Support/djtools/reports/` before moving anything, and
  won't move anything if the report can't be written.
- To undo a run, copy its report to `/tmp/prune-report.txt` and follow
  [Recovering a mistake](#recovering-a-mistake). The restore script currently
  has its collection paths hard-coded; set `DJ` and `MUSIC` at the top of
  `tools/restore-from-trash.py` to your collection folder first.
- Settings live in `~/Library/Application Support/djtools/config.json`. Delete it
  to reset.

## Design

See `docs/superpowers/specs/` — the specs record the measured state of the collection and
the filesystem quirks (APFS case- and normalization-insensitivity, rekordbox's mixed
NFC/NFD output) that the implementation depends on.
