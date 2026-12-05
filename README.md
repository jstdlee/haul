# Haul

A restic + rsync backup schedule manager for homelabs: one TOML config, a Go CLI
that owns scheduling and execution, and a native GUI that is just another client
of the same CLI. Agent-friendly by design — every command speaks `--json`.

```
┌──────────┐     ┌───────────────────────┐     ┌─────────┐
│ NSH GUI  │ ──▶ │  haul (Go, single     │ ──▶ │ restic /│
│ (client) │     │  binary: config +     │     │ rsync / │
└──────────┘     │  cron + exec + hooks) │     │ zip+ssh │
┌──────────┐     └───────────────────────┘     └─────────┘
│ agents / │            ▲ writes config & state
│ cron     │            ▼ reads ~/.config/haul/haul.toml
└──────────┘
```

## Install

Download `haul-linux-arm64` from [Releases](../../releases), or build:

```bash
go build -o haul ./cmd/haul
```

Requires Linux (arm64/amd64). `restic` / `rsync` / `zip` are invoked when used by a job.

## What's in a release

Each `haul-vX.Y.Z-linux-<arch>.tar.gz` contains the **one Go binary in three named
personalities** (single source tree):

| file | invocation | what it does |
|---|---|---|
| `haul` | `haul <command>` | full CLI: config CRUD, validate/plan/dry-run/run, log/errors, vault, doctor |
| `haul-daemon` | `ExecStart=/usr/local/bin/haul-daemon` | scheduler daemon (same binary; argv[0] dispatch) |
| (embedded) | `haul gui` | extracts the bundled NSH GUI and launches it (needs `nsh` on PATH) |

```ini
# ~/.config/systemd/user/haul-daemon.service
[Service]
ExecStart=%h/.local/bin/haul-daemon
Restart=on-failure

[Install]
WantedBy=default.target
```

## Quick start

```bash
haul config init                  # write a commented sample config
$EDITOR ~/.config/haul/haul.toml  # remotes + jobs
haul validate --json              # structured errors: {ok, errors[{path,field,msg}]}
haul plan --all                   # next fire times per job (cron, no side effects)
haul run <job> --dry-run --json   # exact argv that WOULD run — nothing executes
haul run <job> --json             # real run, appends to history
haul log --tail 20 --json         # history (append-only jsonl)
haul errors                       # failed rows only
haul daemon                       # scheduler loop: cron ticks, flock single-instance,
                                  #   heartbeat state/daemon.json, config re-read per tick
haul doctor --json                # config + vault + binaries + remotes + state dir
```

### Engines

- **restic** — repo = dest path, `RESTIC_PASSWORD` from vault or env; optional `keep` retention (`forget --prune`).
- **rsync** — `rsync -a` over local path or `ssh -p PORT -i KEY user@host:path`; `--delete`, `--bwlimit`, excludes.
- **zip** — pack the source with AES-256 (password from vault), transfer the archive like rsync.

### Vault

Secrets referenced as `vault:<name>` anywhere in the config (job passwords, hook tokens).
`vault.enc` is age-encrypted, mode 0600, unlocked with `HAUL_VAULT_PASS`:

```bash
echo "..." | HAUL_VAULT_PASS=... haul secret set repo-password
```

### Hooks

Fire on failure (always) and recovery (first ok after a failure); plain successes stay quiet.
Streak counts persist in `state/notify.json`. Channels: web callback (custom headers,
`Bearer vault:ref` supported), Telegram, ntfy (Bearer or basic auth).

```bash
haul hook test web     # send a synthetic event to verify wiring
```

### Connectivity checks

```bash
haul remotes check nas --json
# layered probes: icmp/tcp-ping, ssh banner, sftp subsystem, SMB2 negotiation, rsync greeting
```

### Exit codes

`0` ok · `1` validation/usage · `2` runtime failure · `3` lock busy · `4` vault unavailable

## Config

Single TOML file (`$HAUL_CONFIG` or `~/.config/haul/haul.toml`), kept deliberately small:

```toml
version = 1

[[remote]]
name = "nas"
host = "192.168.8.10"
user = "leilei"
key  = "~/.ssh/id_ed25519"

[[job]]
name   = "dev-repos"
engine = "restic"
source = "/home/me/dev"
dest   = { kind = "ssh", remote = "nas", path = "/volume1/backups/dev-repo" }
cron   = "0 4 * * *"
keep   = { daily = 7, weekly = 4, monthly = 6 }

[hooks]
web = { url = "https://example/hook", headers = { Authorization = "Bearer vault:webhook" } }
```

See [`SPEC.md`](SPEC.md) for the full schema and design notes.

## GUI (optional)

`gui/` contains an [NSH](https://nsh.dev) single-file TSX app (`App.tsx`) that renders the same
config and history by shelling out to the `haul` binary (`capabilities.process.execute`). It is a
pure client — the GUI never writes config itself. Run it during development with `nsh run`.

## Design principles

- **File is the single source of truth.** Config is one TOML file; CLI, GUI and agents all read it.
- **The Go core is the only writer.** The GUI shells out to `haul`; it never edits the config file.
- **Dry-run first.** `--dry-run` prints the exact argv; secrets never appear in argv.
- **Agent ergonomics.** `--json` everywhere, documented exit codes, `validate`/`plan`/`doctor`.

## Status

v0.1.0 — CLI and daemon are working; used daily on arm64 Linux. GUI is functional against the
same CLI. Not yet audited for hostile-input edge cases; treat as beta.

## License

MIT — see [LICENSE](LICENSE).
