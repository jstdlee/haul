# Haul — core + CLI spec (Milestone 1)

Go module at `haul/` in this workspace (host edits; build/test/run inside the wb-haul container via
`~/dev/workbench/wb.sh exec haul ...`). The NSH GUI in `app/` is a FUTURE milestone — do not touch it now.

## Role of haul

Haul manages backup schedules. `haul` (Go) is the ONLY owner of config, scheduling, execution,
notifications. The GUI is a thin client over the CLI's JSON interface. Agents use the CLI.

## Config file (single source of truth)

Default path `$HAUL_CONFIG` or `~/.config/haul/haul.toml`. Keep it SIMPLE — few fields, TOML, flat.

```toml
version = 1

[defaults]
concurrency = 1          # max parallel jobs
bandwidth = ""           # e.g. "5M" KB/s limit for rsync, empty = unlimited
state_dir = ""           # default: same dir as config, "state/" below it

[[remote]]               # ssh destination hosts
name = "nas"
host = "192.168.8.10"
port = 22
user = "leilei"
key = "~/.ssh/id_ed25519"   # optional

[[job]]
name = "dev-repos"
engine = "restic"           # restic | rsync | zip
source = "/home/leilei/dev"
dest = { kind = "ssh", remote = "nas", path = "/volume1/backups/dev-repo" }
                            # or { kind = "local", path = "/mnt/usb/x" }
cron = "0 4 30 * *"         # 5-field cron
paused = false
excludes = ["*.tmp", "node_modules/"]   # optional
keep = { daily = 7, weekly = 4, monthly = 6 }   # restic only, optional
rsync_opts = ["--delete"]   # rsync only, optional
zip_password_ref = "vault:dev-zip"      # zip engine only, optional vault ref

[hooks]                     # optional, fired on success/failure/recovery
web = { url = "https://example/hook", headers = { Authorization = "Bearer vault:webhook" } }
telegram = { chat_id = "-100123", token_ref = "vault:tg" }
ntfy = { url = "https://ntfy.example/haul", auth_ref = "vault:ntfy" }

[vault]                     # optional encrypted secrets store
path = ""                   # default: vault.enc next to config (age-encrypted, 0600)
```

Validation (haul validate):
- TOML parses; version == 1; unique job/remote names; engine in set; dest.kind in set;
  dest.remote must reference an existing [[remote]] when kind = "ssh"; cron is valid 5-field;
  restic needs source+dest; keep.* >= 0. zip needs zip_password_ref only if password wanted.
- Output JSON: { ok: bool, errors: [{ path, field, msg }], warnings: [...] }. Exit 0/1.
- `haul config path`, `haul config init` (writes a commented sample).

## Vault

Secrets referenced as `vault:<name>` anywhere in config. File `vault.enc` (age symmetric, 0600)
encrypted with passphrase from env HAUL_VAULT_PASS. CLI: `haul secret set <name>` (reads stdin,
no echo, never logged), `haul secret list --json` (names only), `haul secret del <name>`.
If a config references a missing secret → validate error. Plaintext secrets in config = warning.

## Cron + plan

- 5-field cron parser (standard: m h dom mon dow, `*`, `*/n`, ranges, lists). Own implementation,
  table-tested (go test), no external deps for this.
- `haul plan <job> [-n 5]` → next N fire times as RFC3339 (also --json). `haul plan --all` lists every job.

## Execution (real, not simulated)

- Build argv per engine:
  - restic: `restic backup <source>` with env RESTIC_REPOSITORY/RESTIC_PASSWORD (repo = dest path,
    password from vault ref `restic:<job>` or HAUL_RESTIC_PASSWORD env; if neither → dry-run still works,
    real run errors cleanly). Post-run: `restic forget --keep-daily N ... --prune` only if keep set.
  - rsync: `rsync -a [--delete] [--compress] [--bwlimit] [--exclude ...] <source> <dest>`
    where dest = remote → `rsync` over ssh wrapper `ssh -p PORT -i KEY user@host:path`.
  - zip: create `<job>.zip` (password AES-256 if zip_password_ref) from source (file or dir, recursive)
    in a temp dir, then transfer like rsync engine to dest path, then remove temp.
- dry-run: print the exact argv lines (each as JSON array + shell-quoted) to stdout; --json adds
  { job, engine, argv: [[...],...], env: {k:"<redacted>"} }. NOTHING executes, no state write.
- Real run: stream combined output to state log; capture exit code, duration, bytes if available
  (rsync stats line, restic summary). On restic: snapshot id if parseable.
- Re-entrancy: flock on `state/<job>.lock` — a second run of same job fails fast with clear error.

## State (history)

`state/history.jsonl`, append-only, one JSON per line:
{ ts, job, engine, status: ok|failed, exit, duration_ms, bytes?, snapshot?, error?, dry_run? }
Rotate at 5MB → history.jsonl.1 (keep 2). CLI:
- `haul log [--job X] [--status ok|failed] [--tail N] [--json]`
- `haul errors [--tail N]` = log filtered to failed, human-readable red lines
- `haul jobs list --json` → [{name, engine, dest, cron, paused, last_status, last_ts, next_in_min}]
- `haul jobs get <name> --json`, `haul jobs add|set` (from `--toml <string or @file>`; validate first,
  refuse overwrite with `--force`), `haul jobs del <name>` (asks nothing, prints what it did; --force not needed but prints warning), `haul jobs pause/resume <name>`
- `haul remotes list|add|del`, `haul remotes check <name> [--json]` — detector milestone (M2)

Every command: `--json` flag (machine), no color when not a TTY, documented exit codes
(0 ok, 1 validation/usage, 2 runtime failure, 3 lock busy, 4 vault unavailable).

## Milestone 1 deliverables (THIS task)

1. `haul/go.mod` (module haul, go 1.27), deps: cobra (CLI) + BurntSushi/toml only. stdlib elsewhere.
   golang.org/x/term ok for secret input.
2. Packages: `internal/config`, `internal/cron`, `internal/state`, `internal/vault`, `internal/exec`,
   `cmd/haul` (cobra root + subcommands above).
3. Commands DONE in M1: version, config path/init, validate, jobs (list/get/add/set/del/pause/resume),
   remotes list, plan, run (--dry-run real, real exec too), log, errors, secret set/list/del.
   Detector (`remotes check`) and hooks/daemon/GUI = M2, stub only (return "not implemented (M2)" exit 4? use exit 2 with clear msg).
4. Tests (go test): cron table tests (≥12 cases incl. */n, ranges, lists, dom/dow), config validate
   table tests, state roundtrip. `go vet` clean.
5. Build in wb-haul container: `cd /work/haul && go build ./... && go vet ./... && go test ./...`
6. Demo with a sample config in /work/haul/demo/haul.toml (3 jobs: restic-ssh, rsync-local, zip-local;
   2 remotes): show `haul validate` ok, one invalid variant failing with JSON errors, `haul plan`,
   `haul run zip-demo --dry-run --json`, `haul run rsync-local` REAL against /work/haul/demo/seed
   (tiny dir) writing to /work/haul/demo/out, then `haul log --json` showing the ok row.
   Save demo output to `haul/outputs/m1-demo.md`.
7. Do NOT touch app/, tmp/, work/ dirs. Commit nothing (host side: leave files; I commit after review).

## Container notes

- wb-haul: `~/dev/workbench/wb.sh exec haul bash -c '...'` — cwd /work = this workspace.
- go 1.27 at /usr/local/go/bin (already on PATH). Network ok for go mod download.
- pkill: never match your own cmdline (use [x] trick or stdin patterns).

## Milestone 2 (NOT this task; keep interfaces open)

daemon (`haul daemon` + scheduler loop + systemd unit generator), hooks (web/tg/ntfy with retry +
throttle + recovery), remotes check (tcp+handshake: ssh banner, sftp subsystem, smb 445 negotiation,
rsync 873), `haul doctor`, GUI rewiring (jobs from `haul` CLI, light theme default, Problems view).
