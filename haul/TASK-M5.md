# TASK: Haul M5 — port the approved Stitch design into the real NSH GUI (1:1)

Read `haul/SPEC-M5.md` first. It is the contract (tokens, five screens, hard rules,
verification). Do not deviate from it silently.

## Design reference (approved final versions — Tailwind mockups)
Rebuild layout/hierarchy/copy/colour with NSH primitives; do NOT copy their CSS.
- `outputs/stitch-uiux-review/01-dashboard.html`
- `outputs/stitch-uiux-review/02-jobs.html`
- `outputs/stitch-uiux-review/03-remote-editor.html`
- `outputs/stitch-uiux-review/04-history.html`

## Target
`app/App.tsx` (single-file NSH TSX, ~1915 lines, NOT React). After finishing,
`haul/gui/App.tsx` must be byte-identical (`cp app/App.tsx haul/gui/App.tsx`).

## Environment
- Workbench container: `~/dev/workbench/wb.sh exec haul bash -c '...'`; binds at `/work`.
- Check: `cd /work && nsh check app/`. Go: `cd /work/haul && go vet ./... && go test ./...`.
- Read the existing `app/App.tsx` for established patterns: signals, computed,
  `haulRun` / `haulJson` / `haulRunWithStdin`, `refreshAll`, toasts, `If` / `Each` globals,
  `numberOfLines` via `style`.

## Must preserve (no regressions)
- Every existing action and CLI wiring: run now, skip next / cancel skip, pause / resume,
  job edit + save, job delete with confirm, remote add / edit / test connection / delete,
  write-only password via `--password-stdin` on child stdin, toasts, HAUL_CONFIG handling.
- No new CLI commands. No config or state format change. No simulated data anywhere.

## Screens to rebuild
1. Shell: left dark sidebar 220px `#14161c` (wordmark, four nav rows with active state,
   daemon status block pinned at bottom) replacing the current top Tab bar; content
   column on `#f7f7f4`.
2. Dashboard: hero card (countdown, job, src → dst, Run now / Skip next) + four fleet
   tiles + schedule table **with the new `Backup src → dst` column** + recent activity
   (deleted jobs muted with explicit tag) + footer tip.
3. Jobs: table with search + status filter, plus a **full-width** detail panel below the
   table with `Details` / `Edit` tabs where Source and Destination are editable inputs
   prefilled from the selected row (changing row refills them).
4. Remotes: cards with last-check chips; editor modal per the mockup (write-only
   password, vault wording, probe strip).
5. History: summary strip + run log table (status pill with icon + label, trigger chip,
   muted deleted rows) + pagination footer.

Colour tokens exactly as in the spec. Monospace only for machine strings (paths, cron,
sizes, durations, countdowns, hosts). Icons: reuse the app's existing glyph approach;
no icon fonts, no emoji.

## Verification (report evidence for each)
1. `nsh check` clean for `app/` and `haul/gui/`.
2. `cmp app/App.tsx haul/gui/App.tsx` → identical.
3. `go vet ./...` and `go test ./...` green.
4. Run the app in the container against the demo config
   (`HAUL_CONFIG=/work/haul/demo/haul.toml`) via `nsh run app/` with a display, and
   capture screenshots of Dashboard, Jobs (Edit tab visible with prefilled Source and
   Destination), Remotes (editor modal open), and History. Save them under
   `haul/outputs/m5-shots/`.
5. Exercise for real: Run now, Skip next → Cancel skip, Edit remote (prefill then save),
   Pause/Resume. Confirm each through the CLI state (history.jsonl, skip-next.json).

## Deliverable
Write `haul/outputs/m5-report.md`: what changed, screenshots paths, any deviation from
the mockups, honestly. Do not git commit. Do not tag a release.
