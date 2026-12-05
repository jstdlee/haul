# M4 demo evidence — Run now / Skip next

All commands below ran inside **`wb-haul`** (`~/dev/workbench/wb.sh exec haul bash -c ...`),
with the workspace bound at `/work`. CLI binary: `/work/haul/bin/haul` (rebuilt from
`go build ./cmd/haul`). No simulated actions, no stub data, no secrets in the demo config.

## 1. Config remains single-writer (no new field)

Demo config (scratch, under container `/tmp/haul-m4/haul.toml`; removed after the transcript):

```toml
version = 1
[defaults]
  concurrency = 1
  state_dir = "/tmp/haul-m4/state"
[[job]]
  name = "minute-check"
  engine = "rsync"
  source = "/tmp/haul-m4/src"
  cron = "* * * * *"
  [job.dest]
    kind = "local"
    path = "/tmp/haul-m4/out"
```

```
$ grep -c -E "skip_next|skip-next" /tmp/haul-m4/haul.toml
0
```

The marker lives only in `/tmp/haul-m4/state/skip-next.json`; `haul.toml` was not rewritten.

## 2. CLI set / clear JSON (real CLI)

```
$ export HAUL_CONFIG=/tmp/haul-m4/haul.toml
$ bin/haul jobs skip-next minute-check --json
{
  "job": "minute-check",
  "skip_next": true,
  "set_at": "2026-12-05T12:06:29Z"
}

$ bin/haul jobs list --json | grep skip_next
    "skip_next": true

$ cat /tmp/haul-m4/state/skip-next.json
{
  "minute-check": "2026-12-05T12:06:29Z"
}

$ bin/haul jobs skip-next minute-check --clear --json
{
  "job": "minute-check",
  "skip_next": false,
  "set_at": ""
}

$ bin/haul jobs skip-next no-such-job --json 2>&1; echo "exit=$?"
haul: no job named "no-such-job"
exit=1

$ bin/haul jobs skip-next minute-check --json   # re-arm before the daemon run
{
  "job": "minute-check",
  "skip_next": true,
  "set_at": "2026-12-05T12:06:29Z"
}
```

`get --json` also carries the flag (`"skip_next": true`) so the GUI can render the badge.

## 3. Real daemon tick: skip consumed once, then normal run next minute

Job cron is `* * * * *`. Marker armed before launch; daemon started just after a minute
boundary so the initial tick is the "next scheduled fire" under test.

```
$ sec=$(date +%S); sleep $((60 - 10#$sec + 2)); bin/haul daemon > /tmp/haul-m4/daemon.log 2>&1 &
$ # ~8s later, same minute (2026-12-05T12:07:10Z):
$ cat /tmp/haul-m4/daemon.log
haul daemon started (pid 1585, ticks every 30s)
daemon: skipped next scheduled run for minute-check

$ cat /tmp/haul-m4/state/skip-next.json
{}
$ [ -f /tmp/haul-m4/state/history.jsonl ] && wc -l < /tmp/haul-m4/state/history.jsonl || echo "no history file"
no history file
$ bin/haul jobs get minute-check --json | grep skip_next
  "skip_next": false

$ # after the next minute boundary (2026-12-05T12:08:05Z):
$ cat /tmp/haul-m4/daemon.log
haul daemon started (pid 1585, ticks every 30s)
daemon: skipped next scheduled run for minute-check
haul daemon tick 12:07:32
haul daemon tick 12:08:02
  minute-check: ok

$ cat /tmp/haul-m4/state/history.jsonl
{"ts":"2026-12-05T12:08:02Z","job":"minute-check","engine":"rsync","status":"ok","exit":0,"duration_ms":44,"bytes":9,"trigger":"schedule"}

$ kill -TERM 1585   # daemon logged clean shutdown; no process left running
```

Facts from the transcript: the skip wrote **no** history row (no fake ok/failed), the marker
was consumed exactly once (`{}` afterwards), the same-minute 12:07:32 tick did not rerun the
job (fired key), and the next minute 12:08:02 ran the real rsync backup.

## 4. Run-now path is the real CLI action (no simulation)

The Dashboard button calls the same `startRun(id)` as the Jobs menu; that invokes
`haulRun(["run", job.name, "--json"], 600000)` (`process.run`). Real CLI check:

```
$ HAUL_CONFIG=/tmp/haul-m4/haul.toml bin/haul run minute-check --json
{
  "bytes": 0,
  "duration_ms": 44,
  "engine": "rsync",
  "error": "",
  "exit": 0,
  "job": "minute-check",
  "snapshot": "",
  "status": "ok"
}
$ find /tmp/haul-m4/out -type f -exec sh -c "echo \$1; cat \$1" _ {} \;
/tmp/haul-m4/out/src/note.txt
hello m4
```

## 5. GUI source references (both copies byte-identical)

`app/App.tsx` (line numbers from the final file):

- `239` — `skipNext: !!r.skip_next,` (boundary mapping from `jobs list --json`)
- `603-615` — `toggleSkipNext(id)` → `haulRun(["jobs", "skip-next", name])` /
  `--clear`, `refreshAll()`, toast `Skipping next run of <name>`; no state-file access.
- `1004-1005` — muted `skipping next` badge while armed.
- `1012-1017` — **Run now** button: `startRun(j().id)`, disabled while running,
  `accessibilityLabel="Run now <name>"`.
- `1020-1025` — **Skip next** / **Cancel skip** button with `toggleSkipNext(j().id)`
  and `accessibilityLabel`.

The embedded copy has identical lines. Verification:

```
$ sha256sum app/App.tsx haul/gui/App.tsx
640761e70975a90a0c0b25a972bacbcbb529ef28b288facb9458df7908de02d1  app/App.tsx
640761e70975a90a0c0b25a972bacbcbb529ef28b288facb9458df7908de02d1  haul/gui/App.tsx
```

## 6. Verification (final state, container)

```
$ cd /work/haul && go test -count=1 ./...
ok  haul/cmd/haul      0.016s
ok  haul/internal/config 0.012s
ok  haul/internal/cron 0.010s
ok  haul/internal/daemon 0.011s
ok  haul/internal/exec 0.079s
ok  haul/internal/hooks 4.024s
ok  haul/internal/probe 4.019s
ok  haul/internal/state 1.537s
ok  haul/internal/vault 1.548s
?   haul/gui [no test files]

$ go vet ./...                 # clean
$ cd /work && nsh check app/   # clean
$ nsh check haul/gui/          # clean
$ nsh test app/                # 1 passed
$ nsh test haul/gui/           # 1 passed
```

Go tests: 72 total (64 pre-existing + 8 new). New tests cover state roundtrip/persistence,
consume-once, lock contention, `FilterSkipped` minute semantics, CLI JSON shape and the
daemon tick consuming a marker without writing history.

## 7. Cleanup / honesty

- Demo config, state, logs and seed data lived in container `/tmp/haul-m4` and were removed
  after this transcript; the demo daemon was stopped with SIGTERM. Rebuilt `bin/haul` was
  restored to its pre-M4 version.
- No secret, vault entry, password or simulated flag was used anywhere in the demo.
- Deviation from the SPEC API wording: the state functions are methods on `*state.Store`
  (`s.LoadSkipNext()`, `s.SetSkipNext(job)`, `s.ClearSkipNext(job)`,
  `s.ConsumeSkipNext(jobs)`), which is the existing convention for state-dir scoped
  operations. `LoadSkipNext` returns `map[string]string` (job → RFC3339 `set_at`) because the
  CLI JSON contract requires the set-at timestamp; the daemon converts it to the
  `map[string]bool` expected by `FilterSkipped`. No functional deviation.
