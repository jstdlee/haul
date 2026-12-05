# SPEC-M3: remote auth + remote source + overwrite-only secrets

Build on the existing haul/ Go module + app/ NSH GUI (both green). Read haul/SPEC.md first for
context. Build/test in the wb-haul container (`~/dev/workbench/wb.sh exec haul bash -c '...'`).
Do not git-commit. Do not break M1/M2 interfaces.

## 1. Remote model: auth credentials (password support)

```toml
[[remote]]
name = "nas"
host = "192.168.8.10"
port = 22
user = "leilei"
key = "~/.ssh/id_ed25519"          # optional (key auth)
password = "vault:nas-password"    # optional (password auth) — MUST be a vault: ref
auth = "password"                  # "key" | "password"; default: key if key set else password
```

- **Password is never stored in config.** CLI/GUI write it to the vault as secret
  `remote-<name>` and the config only holds `password = "vault:remote-<name>"`.
  Plaintext password in config → validate ERROR (not warning).
- `haul remotes list --json` / `get --json`: expose `password: "set" | ""` and `auth` — never the secret.
- validate: auth value must be key|password; if auth=password a password ref must exist; vault ref
  resolution check as today (missing secret → error when vault openable, warning otherwise).

## 2. Remote CRUD with edit + rename

- `haul remotes add --name --host [--port] [--user] [--key] [--auth]` (+ `--password-stdin` to store
  the secret) — existing.
- NEW `haul remotes edit <name> [--host] [--port] [--user] [--key] [--auth] [--new-name]
  [--password-stdin | --clear-password]`:
  - Flags given are merged; omitted fields unchanged; `--password-stdin` overwrites the vault secret;
    `--clear-password` removes the secret + the ref.
  - `--new-name` renames: config rewritten; if jobs reference the old name, print a WARNING line
    per affected job (they keep the old name → next `haul validate` errors).
- `remotes get <name> --json` returns the full remote (password = "set"/"").
- Tests: edit merge semantics, rename warnings, vault roundtrip, no-secret-leak in JSON.

## 3. Remote check: authenticated probes (not just ping)

`haul remotes check <name> --json` keeps the layered shape but adds AUTHENTICATED probes when the
material is available:

- ssh: TCP+banner as today; THEN if auth material exists —
  - key auth: `ssh -p <port> -i <key> -o BatchMode=yes -o ConnectTimeout=5 -o StrictHostKeyChecking=no user@host true`
    → { status: ok|failed, detail }
  - password auth: same via `sshpass -p <pw> ssh ...` IF sshpass is on PATH (else status "untested",
    reason "sshpass not installed") — password passed via env `SSHPASS` + `sshpass -e` (NOT argv).
- sftp: with auth → `ssh ... -s sftp` request (ok = subsystem answers with version line).
- smb: TCP 445 + SMB2 negotiation as today; THEN if smbclient is on PATH and auth exists →
  `smbclient -L //host -p 445 -U 'user%pw' -m SMB3` (ok = session+share list; note: password on
  argv is smbclient's only way — document it in a comment, redact in any output).
- Every probe: {status: ok|failed|untested, detail}; untested always carries a reason.
- Unit tests with local fake listeners for ssh banner + auth-path selection logic; the e2e demo uses
  a local sshd-in-container if available else fake listeners.

## 4. Backup source can be remote (pull)

```toml
source = "/local/path"                                        # unchanged meaning
source = { kind = "ssh", remote = "nas", path = "/volume1/photos" }   # NEW: pull
```

- rsync engine: source remote → `rsync [opts] user@host:path <dest>` (pull direction; same
  wrapper/opts as push, incl. ssh auth via key or sshpass as above).
- restic + zip engines with a remote source → validate ERROR: "engine X requires a local source
  (remote source is only supported by rsync)".
- dry-run argv must show the exact remote-source argv (secrets redacted as today).
- GUI job editor: Source gets a type selector (Local path / SSH remote) like Destination, only
  selectable when engine = rsync (others lock to local).

## 5. GUI changes (app/)

- Remote dialog (Add): fields name, host, port, user, key path, auth select (key/password),
  password field (write-only; blank on add = no password).
- Remote EDIT: full edit (host/port/user/key/auth/password/new-name). Password field shows the
  masked placeholder "•••••• (set)" when a secret exists; submitting blank = unchanged; typing =
  overwrite. There is NO read-back of the password anywhere (write-only, overwrite-only).
- Remote rows: auth badge (key/password), password dot indicator, last-check summary line if present.
- The dialog save calls `remotes edit <name> ... --password-stdin` (write the typed password to the
  child's stdin; never argv, never a log).
- Refresh after save; toast on rename warnings if any.

## 6. Deliverables + verification

1. Go: config model + validate + remotes add/edit/check + exec pull + vault autostore. go vet/test green.
2. GUI: dialog + rows + editor source type. `nsh check .` clean in /work/app.
3. Demo transcript `/work/haul/outputs/m3-demo.md`: remote with password (vault), authenticated
   ssh+sftp check against a local sshd in the container (install openssh-server; key-based auth demo
   as password-sshpass may be absent — cover the untested reason), remote-source rsync pull real run
   (127.0.0.1 sshd → pull to local dest), dry-run argv redaction proof, rename warning proof,
   `remotes get --json` leak-proof proof (grep for the secret = 0 hits).
4. Do NOT git commit. Report deviations honestly.
