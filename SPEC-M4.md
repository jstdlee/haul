# SPEC-M4: "Run now" + "Skip next" on Dashboard Next runs

## Goal
Each row in the Dashboard's **Next runs** card gets two explicit actions:
- **Run now** — start the job immediately (real `haul run <job>`; no simulation)
- **Skip next** — skip the *next scheduled fire* of that job (once only), visible as an
  "skipping next" badge while armed, with a way to cancel it.

## Design constraints (non-negotiable)
- **Config remains single-writer**: do NOT add a field to `haul.toml` for this. The marker lives
  in the state directory, managed by the Go core only.
- Skip must survive a daemon restart and a GUI restart (persisted under the state dir).
- Concurrent CLI writes (GUI clicking skip) and daemon reads must be flock-safe.
- GUI only calls the CLI (`haul ... --json`) via `process.run`; never touches state files itself.
- Existing 64 tests must stay green; `go vet` and `nsh check` clean.

## State layer (`internal/state`)
- New file `state/skip-next.json`: JSON map, job name -> RFC3339 time the marker was set.
- API: `LoadSkipNext()`, `SetSkipNext(job)`, `ClearSkipNext(job)`, `ConsumeSkipNext(jobs []string) (consumed []string)`
  — Consume atomically removes markers for the given jobs under the same flock.
- Reuse the state dir flock convention (`state/skip-next.lock`, `LOCK_EX|LOCK_NB`, retry briefly
  rather than failing a daemon tick on contention). Unit test roundtrip + consume semantics.

## CLI (`cmd/haul/jobs_cmd.go`)
- `haul jobs skip-next <name> [--clear] [--json]`:
  - set marker / clear marker; JSON output `{job, skip_next: bool, set_at: string}`.
  - unknown job -> ExitUsage with clear error.
- `haul jobs list --json` / `get --json` include `skip_next: bool` so the GUI can render the badge.
  Add to the existing view structs; do not remove existing fields.

## Daemon (`internal/daemon` + `cmd/haul/daemon_cmd.go`)
- Add testable helper `FilterSkipped(due []config.Job, skip map[string]bool, fired Fired,
  MinuteKey, now) (kept []config.Job, skipped []string)`:
  - a job with a marker is removed from `due`, its minute key is marked fired (so later ticks in the
    same minute don't run it), and its name is returned for marker consumption.
- In `tick()`: load skip markers before `Due()`; call `FilterSkipped`; consume the markers for the
  skipped jobs; print a stderr line `daemon: skipped next scheduled run for <job>`.
- No history entry is written for a skip (avoid faking ok/failed status).
- Tests: skip consumed once; second minute runs normally; fired key prevents same-minute rerun.

## GUI (`app/App.tsx` AND `haul/gui/App.tsx`, keep byte-identical)
- Dashboard "Next runs" rows (currently text-only around `Card title="Next runs"`) get a right-side
  action cluster: small buttons/icons **Run now** and **Skip next** (labels or icons with
  accessibilityLabel).
  - Run now: call the existing `startRun(job.id)` used by Jobs' `⋯` menu; disabled while running.
  - Skip next: call `haulRun(["jobs","skip-next", id])`; on success toast `Skipping next run of <name>`
    and `refreshAll()`. If the job already has `skip_next: true`, the action becomes **Cancel skip**
    (`--clear`) and the row shows a muted `skipping next` badge.
- Reuse existing toast/loading patterns; no simulated state, no local-only flag.
- `nsh check .` clean for both app/ and haul/gui/.

## Verification + delivery
- go test ./... (all packages), go vet ./..., nsh check app/ + haul/gui/.
- Demo transcript `haul/outputs/m4-demo.md`: CLI set/clear JSON, daemon skip consumed once with a
  per-minute cron job (real daemon tick), GUI source references to both actions, no-secret/no-fake.
- Do NOT git commit. Report deviations honestly.
