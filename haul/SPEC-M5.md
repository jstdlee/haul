# SPEC-M5: Port the Stitch design 1:1 into the NSH GUI

## Authority
Design source of truth (final versions):
- `outputs/stitch-uiux-review/01-dashboard.html`
- `outputs/stitch-uiux-review/02-jobs.html`
- `outputs/stitch-uiux-review/03-remote-editor.html`
- `outputs/stitch-uiux-review/04-history.html`

Those are Tailwind HTML mockups. Do NOT copy their CSS. Rebuild the same layout,
hierarchy, copy and colour tokens with NSH primitives (`View`, `Text`, `Button`,
`Input`, `Select`, `Menu`, `Dialog`, `Switch`, `Tab`) plus the `style` prop.
NSH supports arbitrary hex colours, grid, shadows and radii, so the palette must be
reproduced exactly rather than approximated with theme defaults.

## Design tokens (use these literals everywhere)
```
sidebar #14161c · sidebar text #9ba1ac · active row bg #24283a, text #ffffff
canvas  #f7f7f4 · card #ffffff · card border #e5e5df · radius 12
text    #191b22 · muted #6e7977 · eyebrow #8a938f
primary #0f766e · primary hover #0b5f58 · primary text #ffffff
healthy #15803d · warning #b45309 · danger #b91c1c
chip bg #f3f3fc · chip border #ededf6
type: eyebrow 11 uppercase +0.04em · body 13 · label 14/600 · headline 18/600 · hero 28/600 (mono)
```
Monospace style ONLY for machine strings: paths, cron, sizes, durations, countdowns,
snapshot ids, remote host strings. Everything else uses the default sans.

## Screen 1 — App shell (left sidebar replaces the top Tab bar)
- Fixed sidebar 220px `#14161c`, full height: "Haul" wordmark with the existing backup
  glyph; nav rows Dashboard / Jobs / Remotes / History. Active row `#24283a` background,
  white text, 4px left accent `#0f766e`. Bottom pinned daemon block: green dot +
  "daemon running · 30s tick" + version.
- Keep the existing `activeTab` signal driving content; the sidebar sets it.
- Content column on `#f7f7f4`, 24px padding, content max width 1200.
- Top bar: page title 18/600; right side keeps the primary action and search/filter.

## Screen 2 — Dashboard
1. Hero card (white, radius 12, 24px padding): eyebrow `NEXT BACKUP`; 28px monospace
   countdown with wall-clock start beneath; job name 18/600; engine chip; status chip
   `on schedule` / `paused` / `failed`; one line `source → destination` monospace muted;
   right side `Run now` (primary) + `Skip next` (outlined). Skip armed ⇒ `skipping next`
   warning chip and button becomes `Cancel skip`. Nothing scheduled ⇒ card says so.
2. Fleet strip: four tiles, eyebrow label + 28px number — Total jobs / Active / Paused /
   Failed in 7d.
3. Schedule table: Job / Engine / Cadence / **Backup src → dst** / Next / Status / Actions.
   src→dst monospace muted single line ellipsis. Status always label + icon + colour.
   Row ⋯ menu keeps existing actions.
4. Recent activity: status icon + label, timestamp, job, monospace source → destination,
   size, duration, trigger chip. Deleted jobs muted with explicit `job deleted` tag.
5. Footer hint line about Run now / Skip next semantics.

## Screen 3 — Jobs
- Table-first: Job / Engine / Source → destination / Cadence / Status / Last run /
  Actions (Run now, Edit, Pause, ⋯). Search field + status filter in the top bar.
- **Full-width detail panel below the table** (not a right rail): header with status dot,
  job name, engine chip; `Details` / `Edit` tab switcher; caption `Loaded from selected
  job`; two-column field grid where **Source and Destination are editable inputs
  pre-filled from the selected job**; then Schedule (cron + human text), Includes/Excludes
  chips, Retention; footer `Save changes` (primary) + `Cancel`, right aligned.
- Selecting another row refills both inputs from that job.

## Screen 4 — Remotes + Remote editor
- Cards: name, auth chips, host:port, monospace key path, last-check chips (`ping ok`,
  `tcp ok`, `ssh banner ok`, `ssh auth failed`, `sftp fail`) coloured per result, ⋯ menu.
- Editor modal: title `Add remote` / `Edit remote — <name>`; subtitle about the vault;
  Name / Host / Port / User / Auth segmented (`SSH key` | `Password`) / key path;
  write-only password with hints "Leave blank to keep the stored password" and
  "A new password overwrites the stored one. Values are never read back."; probe strip
  with Test connection; footer Cancel + Save. Keep the mount-on-open fix and
  `--password-stdin` behaviour untouched.

## Screen 5 — History
- Top bar: title, search, status filter, time range, Export JSON.
- Summary strip: Total runs / Healthy / Errors / Volume.
- Table: STATUS / JOB / WHEN / SOURCE → DESTINATION / SIZE / DURATION / TRIGGER. Status
  is a pill with icon + label; failed rows show the error note; deleted jobs muted.
- Footer: "Showing N of M runs" with Previous / Next.

## Hard rules
- `app/App.tsx` and `haul/gui/App.tsx` must stay byte-identical after the port.
- No new CLI commands, no config schema change, no state format change. All data still
  comes from the existing `haul ... --json` calls; every action still goes through the CLI.
- Keep every existing behaviour working: run now, skip next / cancel skip, pause / resume,
  edit job, delete job, remote add/edit/test/delete, password write-only, toast feedback,
  `--password-stdin` via child stdin, HAUL_CONFIG handling.
- Dark mode: the design is light-first. Keep the current appearance config, but the
  sidebar stays `#14161c` in both modes.
- Icons: reuse the glyph approach already in the app; no icon fonts, no emoji.
- NSH specifics: single-file TSX, no React; component bodies run once and signals are read
  inside bindings; `If` / `Each` are globals; use the `style` prop for colours/radii.

## Verification (must all pass)
1. `nsh check` clean for `app/` and `haul/gui/`.
2. `cmp app/App.tsx haul/gui/App.tsx` reports identical.
3. `go test ./...` and `go vet ./...` still green (GUI changes must not break the Go build).
4. Run the app in the wb-haul container against the demo config, capture screenshots of
   Dashboard, Jobs (with the Edit tab showing prefilled Source/Destination), Remotes
   (editor modal open), History, and visually confirm each against the HTML mockup.
5. Exercise the interactive paths for real: Run now, Skip next → Cancel skip, Edit remote
   prefills and saves, Pause/Resume. No simulated state anywhere.

## Deliverable
- Report what changed, screenshots, any deviation from the mockups, honestly.
- Do not git commit. Do not tag a release.
