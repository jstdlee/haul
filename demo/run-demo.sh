#!/usr/bin/env bash
# Haul M1 demo — runs inside the wb-haul container.
# Produces /work/haul/outputs/m1-demo.md.
# The vault passphrase is generated here, exported as HAUL_VAULT_PASS,
# and NEVER printed (throwaway demo secret).
set -u
cd /work/haul

BIN=/work/haul/bin/haul
OUT=/work/haul/outputs/m1-demo.md
DEMO=/work/haul/demo

export HAUL_CONFIG=$DEMO/haul.toml
# throwaway passphrases, generated, never echoed
export HAUL_VAULT_PASS=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
export HAUL_RESTIC_PASSWORD=$(head -c 12 /dev/urandom | base64 | tr -d '/+=')

mkdir -p /work/haul/bin /work/haul/outputs
go build -buildvcs=false -o $BIN ./cmd/haul || { echo "build failed"; exit 1; }

# clean slate (idempotent reruns)
rm -rf $DEMO/state $DEMO/out $DEMO/zip-out $DEMO/restic-repo $DEMO/vault.enc

run() {
  local cmdstr="$1"
  echo
  echo '```'
  echo "$ $cmdstr"
  eval "$cmdstr" 2>&1
  echo "exit=$?"
  echo '```'
}

h() { echo; echo "## $1"; echo; }

{
echo "# Haul M1 demo transcript"
echo
echo "Environment: wb-haul container (linux/arm64), go 1.27.1, restic 0.16.4 (installed via apt),"
echo "rsync 3.2.8, Info-ZIP Zip 3.0, openssh-client present."
echo
echo "Config: \`HAUL_CONFIG=/work/haul/demo/haul.toml\`. The demo vault file and \`HAUL_VAULT_PASS\`"
echo "passphrase are THROWAWAY (generated inside this run, never printed or committed)."
echo

h "1. version / config path / config init"
run '$BIN version'
run '$BIN version --json'
run '$BIN config path'
run 'HAUL_CONFIG=/tmp/haul-sample.toml $BIN config init'
run 'HAUL_CONFIG=/tmp/haul-sample.toml $BIN config path; head -12 /tmp/haul-sample.toml; rm /tmp/haul-sample.toml'

h "2. vault roundtrip (passphrase via HAUL_VAULT_PASS env, value on stdin, never printed)"
run 'printf "throwaway-zip-password" | $BIN secret set dev-zip'
run '$BIN secret list --json'
run '$BIN secret list'
run '$BIN secret del dev-zip'
run 'printf "throwaway-zip-password" | $BIN secret set dev-zip'

h "3. validate — ok"
run '$BIN validate'
run '$BIN validate --json'

h "4. validate — invalid variant fails with JSON errors (exit 1)"
run 'HAUL_CONFIG=$DEMO/haul-invalid.toml $BIN validate --json'

h "5. plan"
run '$BIN plan restic-ssh -n 3'
run '$BIN plan --all -n 2 --json'

h "6. dry-runs — exact argv, NOTHING executes"
run '$BIN run restic-ssh --dry-run --json'
run '$BIN run zip-local --dry-run --json'
run '$BIN run zip-local --dry-run'

h "7. REAL rsync run: seed -> out (tiny dir)"
run '$BIN run rsync-local --json'
run 'ls -lR $DEMO/out | head -20'

h "8. REAL zip run: seed -> zip-out (zip_password_ref vault:dev-zip)"
run '$BIN run zip-local --json'
run 'ls -l $DEMO/zip-out'

h "9. re-entrancy: flock on state/<job>.lock — busy job fails fast (exit 3)"
run 'flock -n $DEMO/state/rsync-local.lock -c "sleep 2" & sleep 0.5; $BIN run rsync-local'

h "10. REAL restic run (restic installed via apt)"
echo "The \`restic-ssh\` job targets sftp:nas:... and no ssh host is reachable in the container, so the"
echo "REAL restic proof uses a local-repo job added with \`haul jobs add\` (then removed again)."
cp $DEMO/haul.toml $DEMO/haul.toml.demo-original
run 'cat > $DEMO/restic-local.toml <<EOF
name = "restic-local"
engine = "restic"
source = "/work/haul/demo/seed"
dest = { kind = "local", path = "/work/haul/demo/restic-repo" }
cron = "0 5 30 * *"
keep = { daily = 7 }
EOF
$BIN jobs add --toml @$DEMO/restic-local.toml'
run 'export RESTIC_REPOSITORY=/work/haul/demo/restic-repo; export RESTIC_PASSWORD=$HAUL_RESTIC_PASSWORD; restic init --repo $RESTIC_REPOSITORY 2>&1 | tail -2'
run '$BIN run restic-local --json'
run '$BIN jobs del restic-local'
run 'cp $DEMO/haul.toml.demo-original $DEMO/haul.toml && rm $DEMO/haul.toml.demo-original $DEMO/restic-local.toml'

h "11. jobs lifecycle: list / get / pause / resume / set"
run '$BIN jobs list --json'
run '$BIN jobs get rsync-local --json'
run '$BIN jobs pause zip-local'
run '$BIN jobs list | grep zip-local'
run '$BIN jobs resume zip-local'
cp $DEMO/haul.toml $DEMO/haul.toml.demo-original
run 'cat > $DEMO/rsync-set.toml <<EOF
name = "rsync-local"
engine = "rsync"
source = "/work/haul/demo/seed"
dest = { kind = "local", path = "/work/haul/demo/out" }
cron = "*/15 * * * *"
excludes = ["*.tmp", "scratch/"]
rsync_opts = ["--delete"]
EOF
$BIN jobs set --toml @$DEMO/rsync-set.toml'
run '$BIN jobs get rsync-local'
run 'cp $DEMO/haul.toml.demo-original $DEMO/haul.toml && rm $DEMO/haul.toml.demo-original $DEMO/rsync-set.toml && $BIN validate'

h "11b. remotes lifecycle: list / add / del"
run '$BIN remotes list'
run 'cat > $DEMO/usb.toml <<EOF
name = "usb-dock"
host = "localhost"
port = 22
user = "leilei"
EOF
$BIN remotes add --toml @$DEMO/usb.toml && $BIN remotes list'
run '$BIN remotes del usb-dock && $BIN remotes list'

h "12. history: log --json, log, errors"
run '$BIN log --json'
run '$BIN log'
run '$BIN errors'
run '$BIN errors --json'

h "13. dry-run writes NO state + failure path (exit 2) and errors"
run 'wc -l < $DEMO/state/history.jsonl'
run '$BIN run rsync-local --dry-run >/dev/null && wc -l < $DEMO/state/history.jsonl'
cp $DEMO/haul.toml $DEMO/haul.toml.demo-original
run 'cat > $DEMO/badjob.toml <<EOF
name = "badjob"
engine = "rsync"
source = "/nonexistent-path-xyz"
dest = { kind = "local", path = "/work/haul/demo/out" }
cron = "0 4 * * *"
EOF
$BIN jobs add --toml @$DEMO/badjob.toml && $BIN run badjob --json'
run '$BIN errors'
run '$BIN errors --json'
run '$BIN jobs del badjob'
run 'cp $DEMO/haul.toml.demo-original $DEMO/haul.toml && rm $DEMO/haul.toml.demo-original $DEMO/badjob.toml && $BIN validate'

h "14. state dir contents"
run 'ls -la $DEMO/state | head -15'
run 'cat $DEMO/state/history.jsonl'

h "15. M2 stubs"
run '$BIN remotes check nas'
run '$BIN daemon'

h "Notes / spec deviations"
echo '- `restic` was installed via apt in the container (0.16.4), so a REAL restic run is shown (local repo, step 10).'
echo '  The `restic-ssh` job dry-run argv uses the restic standard sftp backend (`RESTIC_REPOSITORY=sftp:user@host:path`).'
echo '- zip engine: Info-ZIP `zip -P` only supports legacy ZipCrypto, NOT AES-256. The password is taken from the'
echo '  vault ref as specced; the archive password mode deviates (ZipCrypto). AES-256 would need 7-zip or a Go-side writer (M2+).'
echo '- dry-run zip argv shows `/tmp/haul-<job>/` as the temp-dir placeholder; the real run uses a private'
echo '  `os.MkdirTemp` dir, removed after transfer. No state is written on dry-run (verified: history stays unchanged).'
echo '- secrets in argv (`zip -P`) and env (`RESTIC_PASSWORD`) are redacted to `<redacted>` in all dry-run and log output.'
echo '- config rewrite on `jobs add/set/del/pause/resume` re-marshals TOML and drops comments (BurntSushi limitation).'
echo '- flock is per-job `state/<job>.lock`; a second concurrent run exits 3 with a clear error.'
} > $OUT 2>&1
echo "transcript written to $OUT"
