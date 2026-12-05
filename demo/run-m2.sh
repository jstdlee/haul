#!/usr/bin/env bash
# M2 demo driver — writes /work/haul/outputs/m2-demo.md.
# Run inside the wb-haul container:  bash /work/haul/demo/run-m2.sh
set -u
DEMO=/work/haul/demo
OUT=/work/haul/outputs/m2-demo.md
BIN=/work/haul/bin/haul
export HAUL_CONFIG=$DEMO/haul.toml
export HAUL_VAULT_PASS=haul-demo-pass

{
h()  { echo; echo "## $1"; echo; }
run(){ echo '$ '"$1"; eval "$1"; echo "  [exit $?]"; echo; }

echo "# Haul M2 demo transcript"
echo
echo "Generated: $(date -u '+%Y-%m-%dT%H:%M:%SZ')   binary: /work/haul/bin/haul   config: $DEMO/haul.toml"
echo "AES-256 zip writer (M1 deviation fix), daemon scheduler, hooks, remotes check, doctor."
echo

h "0. Build + vet + full test suite (go 1.27, wb-haul container)"
run 'cd /work/haul && go build -o bin/haul ./cmd/haul && go vet ./... && echo vet: clean'
run 'cd /work/haul && go test ./... -count=1 2>&1 | grep -v "no test files"'
run 'cd /work/haul && go test ./... -count=1 -v 2>&1 | grep -cE "^--- PASS" | xargs echo "tests passing:"'

h "0b. Demo vault (fresh, per-run): the zip password is generated from urandom"
echo "and stored in the vault WITHOUT ever being printed (the transcript shows"
echo "only the secret NAMES — haul never echoes secret values)."
run 'cd /work/haul && PW=$(head -c 24 /dev/urandom | base64 | tr -d "/+=") && printf %s "$PW" > /tmp/haul-demo-zip-pw && chmod 600 /tmp/haul-demo-zip-pw && printf "%s" "$PW" | $BIN secret set dev-zip > /dev/null && HK=$(head -c 9 /dev/urandom | base64 | tr -d "/+=") && printf "Bearer %s" "$HK" | $BIN secret set webhook-header > /dev/null && echo "vault ready: $( $BIN secret list --json ) (values never printed)"'

h "1. AES-256 zip roundtrip (fixes the M1 Info-ZIP \`zip -P\` ZipCrypto deviation)"
echo "Unit test proves the roundtrip via the same AES library (alexmullins/zip),"
echo "verifies the WinZip AES extra field (0x9901) with strength byte 3 = AES-256,"
echo "and that wrong-password reads never return the plaintext."
echo
run 'cd /work/haul && go test ./internal/exec/ -run "TestPackZip|TestZipPlanArgvShape" -v -count=1 2>&1 | grep -E "^(=== RUN|--- |ok|PASS)"'
echo
echo "Dry-run argv shape (documented 2-step pack+transfer; step 1 is haul's own Go"
echo "writer, never exec'd; the vault password never appears in argv):"
run 'cd /work/haul && $BIN run zip-local --dry-run --json'
echo
echo "Real run (zip-local, zip_password_ref = vault:dev-zip):"
run 'cd /work/haul && $BIN run zip-local --json'
echo
echo "Independent proof with 7z: the archive is WinZip AE-2 AES-256 (compress"
echo "method 99, extra field version AE-2, strength 3); 7z decrypts it with the"
echo "vault password and the extracted tree is identical to the source:"
run 'cd /work/haul/demo/zip-out && 7z l -slt zip-local.zip 2>/dev/null | grep -E "^(Path|Characteristics)" | head -8'
run 'cd /work/haul/demo/zip-out && python3 -c "
import zipfile, struct
z = zipfile.ZipFile(\"zip-local.zip\")
for zi in z.infolist():
    raw, i, found = zi.extra, 0, None
    while i + 4 <= len(raw):
        eid, esz = struct.unpack(\"<HH\", raw[i:i+4])
        if eid == 0x9901:
            ver, vendor, strength, method = struct.unpack(\"<H2sBH\", raw[i+4:i+4+esz])
            found = (ver, vendor.decode(), strength, method)
        i += 4 + esz
    print(zi.filename, \"flag_bits=\"+hex(zi.flag_bits), \"compress_type=\"+str(zi.compress_type), \"AES_extra=\", found)
"'
run 'cd /work/haul/demo/zip-out && rm -rf /tmp/try7z && 7z x -p"$(cat /tmp/haul-demo-zip-pw)" -o/tmp/try7z zip-local.zip >/dev/null && diff -r /tmp/try7z/seed /work/haul/demo/seed && echo "7z roundtrip diff: identical (password read from vault-held value, never printed)"'
echo
echo "Negative control: wrong password fails:"
run 'cd /work/haul/demo/zip-out && 7z t -pwrong-pass zip-local.zip 2>&1 | tail -2'
echo
echo "Info-ZIP unzip (no AES support) refuses the archive — independent confirmation"
echo "that it is not legacy ZipCrypto anymore:"
run 'cd /work/haul/demo/zip-out && unzip -o -P"$(cat /tmp/haul-demo-zip-pw)" zip-local.zip -d /tmp/tryunzip 2>&1 | head -3'

h "2. Daemon scheduler"
echo "A due job is fired by \`haul daemon --once\` into history with trigger=schedule:"
run 'cd /work/haul && cat > /tmp/quicktick.toml <<EOF
name = "quicktick"
engine = "rsync"
source = "/work/haul/demo/seed"
dest = { kind = "local", path = "/work/haul/demo/out" }
cron = "* * * * *"
EOF
$BIN jobs add --toml @/tmp/quicktick.toml'
run 'cd /work/haul && $BIN daemon --once --json'
run 'cd /work/haul && $BIN log --job quicktick --json | tail -8'
echo "Immediate second tick: same-minute dedup (history + in-memory fired set):"
run 'cd /work/haul && $BIN daemon --once --json'

echo
echo "Foreground daemon: single instance (flock state/daemon.lock), 30s ticks,"
echo "heartbeat state/daemon.json, config reload per tick, SIGTERM stop."
echo "A manual \`haul run\` stays allowed meanwhile (per-job flock); a collision"
echo "would make the scheduler skip the job with lock-busy."
run 'cd /work/haul && $BIN daemon > /tmp/daemon.out 2>&1 & echo "daemon pid $!"'
run 'sleep 5 && cat /work/haul/demo/state/daemon.json'
run 'cd /work/haul && $BIN daemon status --json'
echo "Second start must fail with exit 3:"
run 'cd /work/haul && $BIN daemon; echo "second start exit code: $?"'
echo
echo "Config reload: pause the due job WITHOUT restarting the daemon:"
run 'cd /work/haul && before=$($BIN log --job quicktick | wc -l) && $BIN jobs pause quicktick && sleep 40 && after=$($BIN log --job quicktick | wc -l) && echo "quicktick history rows before=$before after=$after (paused job not fired)"'
run 'cd /work/haul && tail -4 /tmp/daemon.out'
echo
echo "Resume: the next tick picks it up again from the reloaded config:"
run 'cd /work/haul && $BIN jobs resume quicktick && sleep 40 && $BIN log --job quicktick --tail 1'
run 'cd /work/haul && tail -3 /tmp/daemon.out'
echo
echo "SIGTERM stops cleanly (lock released):"
run 'kill -TERM $(cat /work/haul/demo/state/daemon.json | python3 -c "import json,sys; print(json.load(sys.stdin)[\"pid\"])") && sleep 1 && tail -2 /tmp/daemon.out'
run 'cd /work/haul && $BIN daemon status --json'
run 'cd /work/haul && $BIN jobs del quicktick'

h "3. Hooks (web / telegram / ntfy)"
echo "Throwaway local webhook listener (python3, demo/webhook_server.py); any"
echo "stale listener is cleared first (note the [v] bracket trick: pkill never"
echo "matches its own command line):"
run 'pkill -f "webhook_ser[v]er" 2>/dev/null; sleep 0.3; cd /work/haul && python3 demo/webhook_server.py > /tmp/webhook.out 2>&1 & sleep 0.5; echo "listener pid $!"'
echo
echo "\`haul hook test web\` sends a synthetic event; the vault-referenced header"
echo "(X-Haul-Demo = vault:webhook-header) is resolved server-side:"
run 'cd /work/haul && $BIN hook test web --json'
run 'sleep 0.4 && cat /tmp/webhook.out'
echo
echo "Per-job hook override: job hookfail overrides [hooks] web with its own URL"
echo "(note: in a standalone \`--toml\` snippet the root IS the job, so the table"
echo "is written as [hooks.web]; in haul.toml it appears as [job.hooks.web]):"
run 'cd /work/haul && cat > /tmp/hookfail.toml <<EOF
name = "hookfail"
engine = "rsync"
source = "/nonexistent-path-xyz"
dest = { kind = "local", path = "/work/haul/demo/out" }
cron = "0 5 31 2 *"
[hooks.web]
  url = "http://127.0.0.1:8999/job-hook"
EOF
$BIN jobs add --toml @/tmp/hookfail.toml > /dev/null && $BIN validate'
echo
echo "Failure fires (always) with the streak counter from state/notify.json:"
run 'cd /work/haul && $BIN run hookfail --json; echo "run exit: $?"'
run 'sleep 0.4 && grep -E "RECEIVED|event|status|streak|error" /tmp/webhook.out | tail -8'
echo "Second failure: streak grows:"
run 'cd /work/haul && $BIN run hookfail --json > /dev/null 2>&1; sleep 0.4; grep -E "streak" /tmp/webhook.out | tail -1'
echo
echo "Fix the job → run ok → RECOVERY event carries the prior streak (2); then"
echo "the streak resets. A plain success after that would NOT notify:"
run 'cd /work/haul && sed -i "s|/nonexistent-path-xyz|/work/haul/demo/seed|" /tmp/hookfail.toml && $BIN jobs set --toml @/tmp/hookfail.toml > /dev/null && $BIN run hookfail --json'
run 'sleep 0.4 && tail -30 /tmp/webhook.out'
echo "state/notify.json (streak state persisted; secrets never stored here):"
run 'cat /work/haul/demo/state/notify.json'
run 'cd /work/haul && $BIN jobs del hookfail'
echo
echo "Telegram and ntfy payloads (bot URL embeds the vault token; ntfy Title/"
echo "Authorization headers, 'Bearer x' verbatim and 'user:pass' → Basic) are"
echo "proven by unit tests against httptest servers — see"
echo "internal/hooks/hooks_test.go (TestSendTelegramPayload, TestSendNtfyForms)."
echo "Real telegram/ntfy endpoints are NOT called in this demo."
run 'cd /work/haul && go test ./internal/hooks/ -run "TestSendTelegram|TestSendNtfy" -v -count=1 2>&1 | grep -E "^(--- |ok)"'

h "4. remotes check (layered probes) + doctor"
echo "Configured demo remotes are fake IPs — expect clean unreachable JSON (exit 2):"
run 'cd /work/haul && $BIN remotes check nas --json; echo "exit: $?"'
run 'cd /work/haul && $BIN remotes check offsite --json; echo "exit: $?"'
echo
echo "REAL check against 127.0.0.1 with local fake listeners (no sshd in this"
echo "container): fake sshd on :2222 (demo/fake_ssh.py), fake rsyncd on :873 and"
echo "fake SMB2 server on :445 (demo/fake_smb.py) answering a canned SMB2"
echo "negotiate response:"
run 'cd /work/haul && python3 demo/fake_ssh.py >/dev/null 2>&1 & python3 demo/fake_rsync.py >/dev/null 2>&1 & python3 demo/fake_smb.py >/dev/null 2>&1 & sleep 0.5; echo "fake listeners up"'
run 'cd /work/haul && cat > /tmp/selftest.toml <<EOF
name = "selftest"
host = "127.0.0.1"
port = 2222
user = "haul"
EOF
$BIN remotes add --force --toml @/tmp/selftest.toml && $BIN remotes check selftest --json; echo "exit: $?"'
echo
echo "Doctor (config, vault, binaries, state dir, remotes best-effort):"
run 'cd /work/haul && $BIN doctor --json; echo "exit: $?"'
run 'cd /work/haul && $BIN doctor'
echo "Doctor on a broken config reports ok:false and exits 2:"
run 'cd /work/haul && printf "version = 2\n" > /tmp/broken.toml && HAUL_CONFIG=/tmp/broken.toml $BIN doctor --json > /dev/null; echo "exit: $?"'
echo
echo "Cleanup: stop fake listeners and webhook receiver, drop the selftest remote:"
run 'pkill -f "fake_[sr]" 2>/dev/null; pkill -f "webhook_ser[v]er" 2>/dev/null; cd /work/haul && $BIN remotes del selftest'

h "5. M1 interfaces unchanged (spot checks)"
run 'cd /work/haul && $BIN validate && $BIN jobs list && $BIN remotes list'
run 'cd /work/haul && $BIN run rsync-local --json'
run 'cd /work/haul && $BIN plan rsync-local -n 2 && $BIN log --tail 3'

h "Notes / deviations"
echo '- No secret VALUES are printed anywhere in this transcript: the demo zip password'
echo '  is generated per run from urandom, stored in the vault unprinted, and handed to'
echo '  7z via a 0600 file; the webhook receiver redacts vault-resolved header values'
echo '  (presence + length only). HAUL_VAULT_PASS in this environment is a synthetic'
echo '  demo-only passphrase.'
echo '- zip engine argv is now haul-internal 2-step: ["haul","zip-pack",<archive>,<source>]'
echo '  + rsync transfer. Step 1 is executed by Plan.Run directly (packZip, AES-256 via'
echo '  github.com/alexmullins/zip when zip_password_ref is set); the vault password never'
echo '  appears in argv (nothing to redact in dry-run zip output).'
echo '- history rows from the daemon carry trigger="schedule" (new optional field;'
echo '  manual `haul run` rows keep the M1 shape exactly).'
echo '- Hooks fire from `haul run` too, not only the scheduler (a run is a run).'
echo '  Fire policy: failure always, recovery = first ok after >= 1 failure,'
echo '  plain success never. Streak persisted in state/notify.json.'
echo '- daemon status --json: the heartbeat key "running" (jobs list) becomes'
echo '  "running_jobs" in the status object because "running" is the boolean flag.'
echo '- icmp probe uses a privileged ICMP socket (container runs as root); if ICMP'
echo '  is forbidden it falls back to a TCP ping of the ssh port and marks method=tcp22.'
echo '- doctor exit 2 only counts core checks (config/vault/bins/state_dir); remote'
echo '  reachability is best-effort information (fake demo IPs stay offline by design).'
echo '- sftp probe is ssh-key based (golang.org/x/crypto/ssh); without a configured'
echo '  key it reports "untested" with the reason instead of probing.'
echo '- config rewrite on remotes/jobs mutations re-marshals TOML and drops comments'
echo '  (BurntSushi limitation, unchanged from M1); hooks sections round-trip fine.'
echo '- standalone `jobs add/set --toml` snippets write per-job hooks as [hooks.web]'
echo '  (root IS the job); inside haul.toml the same data lives at [job.hooks.web].'
} > "$OUT" 2>&1
echo "transcript written to $OUT"
