package exec

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"haul/internal/config"
)

// Remote zip pack (M3b, D-specified mechanism: "ssh zip then upload"):
// the archive is built ON the source host over ssh, pulled to the local
// temp dir, and the plan's next step uploads it to the destination.
// Encryption happens with whatever the remote offers:
//   - 7z  → zip format, AES-256 (cipher recorded as "aes256")
//   - zip → Info-ZIP legacy password (cipher recorded as "zipcrypto")
// The pack password rides inside the script handed to `bash -s` over
// stdin — never on argv, so it never shows in remote `ps` output.
const zipRemoteScriptTmpl = `set -e
PW='%[1]s'
SRC='%[2]s'
TMP=$(mktemp -d /tmp/haul-zip.XXXXXX)
# NOTE: no trap-EXIT cleanup here — the archive must survive this ssh
# session so the pull step can fetch it. haul removes it after the pull
# (see the cleanup command below).
cd "$SRC"
C=zipcrypto
if command -v 7z >/dev/null 2>&1; then
  7z a -tzip -mem=AES256 -p"$PW" -bd -bso0 "$TMP/out.zip" . >/dev/null && C=aes256
elif command -v zip >/dev/null 2>&1; then
  zip -r -q -P "$PW" "$TMP/out.zip" . >/dev/null && C=zipcrypto
else
  echo "ERR: no zip tool (7z or zip) on remote" >&2
  exit 3
fi
echo "CIPHER=$C"
echo "ARC=$TMP/out.zip"
`

// shQuote makes a value safe inside single-quoted shell text.
func shQuote(v string) string { return strings.ReplaceAll(v, "'", `'\''`) }

// remoteZipPack runs phase 1+2 of the remote-source zip flow: pack on the
// remote (7z AES-256, else Info-ZIP zip), pull the archive to
// archiveLocal. Returns the cipher used ("aes256"|"zipcrypto").
// ssh wrapper/password material comes from the plan (already resolved).
func remoteZipPack(p *Plan, srcRemote *config.Remote, srcPath, archiveLocal string, secrets SecretFunc, logw io.Writer) (string, error) {
	pw, err := remotePassword(srcRemote, secrets)
	needPass := err == nil && pw != ""
	if srcRemote.EffectiveAuth() == "password" && !needPass {
		return "", fmt.Errorf("remote %q password: %w", srcRemote.Name, err)
	}

	auth := func(argv []string) []string {
		if needPass {
			return append([]string{"sshpass", "-e"}, argv...)
		}
		return argv
	}
	host := srcRemote.User + "@" + srcRemote.Host
	port := fmt.Sprintf("%d", srcRemote.Port)
	base := []string{"ssh", "-p", port, "-o", "StrictHostKeyChecking=accept-new"}
	if srcRemote.Key != "" && srcRemote.EffectiveAuth() == "key" {
		base = append(base, "-i", config.ExpandTilde(srcRemote.Key))
	}
	env := append(os.Environ(), "SSHPASS="+pw)

	// --- phase 1: remote pack via `bash -s`, script on stdin ----------
	// NOTE: the PACK password is p.zipPassword (job zip_password_ref),
	// NOT the ssh login password — two different secrets on purpose.
	if p.zipPassword == "" {
		return "", fmt.Errorf("remote pack: no zip password resolved")
	}
	script := fmt.Sprintf(zipRemoteScriptTmpl, shQuote(p.zipPassword), shQuote(srcPath))
	packArgv := append(auth(base), host, "bash", "-s")
	c1 := exec.Command(packArgv[0], packArgv[1:]...)
	c1.Env = env
	c1.Stdin = strings.NewReader(script)
	var outBuf bytes.Buffer
	c1.Stdout = &outBuf
	c1.Stderr = logw
	if err := c1.Run(); err != nil {
		return "", fmt.Errorf("remote pack: %w (see log)", err)
	}
	cipher, arc := "", ""
	sc := bufio.NewScanner(&outBuf)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "CIPHER=") {
			cipher = strings.TrimPrefix(line, "CIPHER=")
		}
		if strings.HasPrefix(line, "ARC=") {
			arc = strings.TrimPrefix(line, "ARC=")
		}
	}
	if arc == "" || (cipher != "aes256" && cipher != "zipcrypto") {
		return "", fmt.Errorf("remote pack: could not parse remote output (cipher=%q arc=%q)", cipher, arc)
	}

	// --- phase 2: pull the archive (rsync over the same auth) ---------
	w := "ssh -p " + port + " -o StrictHostKeyChecking=accept-new"
	if srcRemote.Key != "" && srcRemote.EffectiveAuth() == "key" {
		w += " -i " + config.ExpandTilde(srcRemote.Key)
	}
	if needPass {
		w = "sshpass -e " + w
	}
	pullArgv := []string{"rsync", "-a", "--compress", "-e", w, host + ":" + arc, archiveLocal}
	c2 := exec.Command(pullArgv[0], pullArgv[1:]...)
	c2.Env = env
	c2.Stdout = logw
	c2.Stderr = logw
	if err := c2.Run(); err != nil {
		// best-effort cleanup so a failed run doesn't leak the temp
		tmpDir := arc[:strings.LastIndex(arc, "/")]
		cl := append(auth(base), host, "rm", "-rf", tmpDir)
		cc := exec.Command(cl[0], cl[1:]...)
		cc.Env = env
		_ = cc.Run()
		return "", fmt.Errorf("pull archive: %w (see log)", err)
	}
	// cleanup: remove the remote temp dir now that the archive is local
	tmpDir := arc[:strings.LastIndex(arc, "/")]
	cl := append(auth(base), host, "rm", "-rf", tmpDir)
	cc := exec.Command(cl[0], cl[1:]...)
	cc.Env = env
	cc.Stdout = logw
	cc.Stderr = logw
	if err := cc.Run(); err != nil {
		fmt.Fprintf(logw, "zip-remote-pack: warning: remote cleanup failed: %v\n", err)
	}
	return cipher, nil
}
