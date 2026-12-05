// Package exec builds engine argvs (restic / rsync / zip) and runs them
// for real. Dry-run argv printing lives here too: dry-run and real run
// use the SAME argv builder, so what is printed is exactly what runs.
package exec

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"haul/internal/config"
)

// SecretFunc looks up a vault secret by name.
type SecretFunc func(name string) (string, error)

// Redacted is the placeholder substituted for secret values in all
// dry-run argv/env output.
const Redacted = "<redacted>"

// TmpToken is replaced by the real temp dir at execution time (zip engine).
const TmpToken = "__HAUL_TMP__"

// HaulSelf marks an argv line executed by haul itself, not an external
// process. Currently used for the zip engine's pack step ("zip-pack").
const HaulSelf = "haul"

// Plan is a fully resolved execution plan for one job.
type Plan struct {
	Job         string
	Engine      string
	Argv        [][]string        // one argv line per process, in order
	Env         map[string]string // extra env for every process (restic)
	TmpDir      string            // non-empty for zip: temp dir token source
	Desc        string            // human summary
	zipPassword string            // zip engine: resolved archive password (never in argv)
	secrets     []string          // secret values used, for output redaction
}

// Build creates the plan for a job. remote may be nil for local dests.
// bandwidth is the global default bwlimit string ("" = unlimited).
func Build(job config.Job, remote *config.Remote, bandwidth string, secrets SecretFunc) (*Plan, error) {
	p := &Plan{Job: job.Name, Engine: job.Engine, Env: map[string]string{}}

	destPath := job.Dest.Path
	switch job.Engine {
	case "restic":
		repo := destPath
		switch job.Dest.Kind {
		case "ssh":
			// restic's standard ssh backend: sftp:user@host:path
			repo = fmt.Sprintf("sftp:%s@%s:%s", remote.User, remote.Host, destPath)
		case "local":
			repo = config.ExpandTilde(destPath)
		default:
			return nil, fmt.Errorf("restic engine: unsupported dest kind %q", job.Dest.Kind)
		}
		p.Env["RESTIC_REPOSITORY"] = repo
		pwd := os.Getenv("HAUL_RESTIC_PASSWORD")
		if pwd == "" {
			if secrets != nil {
				if v, err := secrets("restic:" + job.Name); err == nil && v != "" {
					pwd = v
				}
			}
		}
		if pwd != "" {
			p.Env["RESTIC_PASSWORD"] = pwd
			p.secrets = append(p.secrets, pwd)
		}
		backup := []string{"restic", "backup", job.Source}
		p.Argv = append(p.Argv, backup)
		if k := job.Keep; k.Daily > 0 || k.Weekly > 0 || k.Monthly > 0 {
			forget := []string{"restic", "forget", "--prune"}
			if k.Daily > 0 {
				forget = append(forget, "--keep-daily", strconv.Itoa(k.Daily))
			}
			if k.Weekly > 0 {
				forget = append(forget, "--keep-weekly", strconv.Itoa(k.Weekly))
			}
			if k.Monthly > 0 {
				forget = append(forget, "--keep-monthly", strconv.Itoa(k.Monthly))
			}
			p.Argv = append(p.Argv, forget)
		}
		p.Desc = fmt.Sprintf("restic backup %s → repo %s", job.Source, repo)

	case "rsync":
		argv := []string{"rsync", "-a", "--stats"}
		if job.Dest.Kind == "ssh" {
			argv = append(argv, "--compress", "-e", sshWrapper(remote))
		}
		if len(job.RsyncOpts) > 0 {
			argv = append(argv, job.RsyncOpts...)
		}
		if bandwidth != "" {
			argv = append(argv, "--bwlimit", bandwidth)
		}
		for _, ex := range job.Excludes {
			argv = append(argv, "--exclude", ex)
		}
		if job.Dest.Kind == "ssh" {
			argv = append(argv, job.Source, fmt.Sprintf("%s@%s:%s", remote.User, remote.Host, destPath))
		} else {
			argv = append(argv, job.Source, destPath)
		}
		p.Argv = append(p.Argv, argv)
		p.Desc = fmt.Sprintf("rsync %s → %s", job.Source, destDescribe(job.Dest, remote))

	case "zip":
		// M2: pack is haul's own Go code — AES-256 when zip_password_ref is
		// set (github.com/alexmullins/zip), fixing the M1 `zip -P` deviation.
		// The argv keeps the two-step pack+transfer shape:
		//
		//   ["haul", "zip-pack", <archive>, <source>]   # step 1: pack (internal,
		//                          never exec'd — Plan.Run calls packZip directly)
		//   ["rsync", "-a", ..., <archive>, <dest>/]    # step 2: transfer, as in M1
		//
		// The archive password is resolved from the vault ref at run time and
		// never appears in argv or logs (nothing to redact here).
		archive := filepath.Join(TmpToken, job.Name+".zip")
		if ref := job.ZipPasswordRef; ref != "" {
			pwd, err := secrets(strings.TrimPrefix(ref, "vault:"))
			if err != nil {
				return nil, fmt.Errorf("zip password: %w", err)
			}
			p.zipPassword = pwd
			p.secrets = append(p.secrets, pwd)
		}
		p.Argv = append(p.Argv, []string{HaulSelf, "zip-pack", archive, job.Source})
		p.Argv = append(p.Argv, transferArgv(archive, job, remote, bandwidth))
		p.TmpDir = TmpToken
		p.Desc = fmt.Sprintf("zip %s → %s (pack via haul AES-256 zip writer)", job.Source, destDescribe(job.Dest, remote))

	default:
		return nil, fmt.Errorf("unknown engine %q", job.Engine)
	}
	return p, nil
}

func sshWrapper(r *config.Remote) string {
	w := fmt.Sprintf("ssh -p %d", r.Port)
	if r.Key != "" {
		w += " -i " + config.ExpandTilde(r.Key)
	}
	return w
}

func destDescribe(d config.Dest, r *config.Remote) string {
	if d.Kind == "ssh" {
		return fmt.Sprintf("%s@%s:%s", r.User, r.Host, d.Path)
	}
	return d.Path
}

// transferArgv mirrors the rsync engine for the zip archive.
func transferArgv(archive string, job config.Job, remote *config.Remote, bandwidth string) []string {
	argv := []string{"rsync", "-a", "--stats"}
	if job.Dest.Kind == "ssh" {
		argv = append(argv, "--compress", "-e", sshWrapper(remote))
	}
	dest := destDescribe(job.Dest, remote)
	if !strings.HasSuffix(dest, "/") {
		dest += "/"
	}
	argv = append(argv, archive, dest)
	return argv
}

// TmpPlaceholder is what dry-run shows in place of the private temp dir.
func TmpPlaceholder(job string) string { return filepath.Join("/tmp", "haul-"+job) }

// ArgvForOutput returns argv lines with secrets redacted and the temp
// token replaced by the dry-run placeholder.
func (p *Plan) ArgvForOutput() [][]string {
	out := make([][]string, len(p.Argv))
	for i, line := range p.Argv {
		l := make([]string, len(line))
		copy(l, line)
		for j, a := range l {
			for _, secret := range p.secrets {
				if secret != "" && strings.Contains(a, secret) {
					l[j] = strings.ReplaceAll(l[j], secret, Redacted)
				}
			}
		}
		if p.TmpDir != "" {
			l = replaceTmp(l, TmpPlaceholder(p.Job))
		}
		out[i] = l
	}
	return out
}

// replaceTmp swaps the TmpToken in an argv line.
func replaceTmp(line []string, dir string) []string {
	out := make([]string, len(line))
	for i, a := range line {
		out[i] = strings.ReplaceAll(a, TmpToken, dir)
	}
	return out
}

// RedactEnv returns env with all values redacted (for dry-run JSON).
func (p *Plan) RedactEnv() map[string]string {
	m := map[string]string{}
	for k := range p.Env {
		m[k] = Redacted
	}
	return m
}

// RunResult carries what a real run produced.
type RunResult struct {
	Exit      int
	Duration  time.Duration
	Bytes     int64
	Snapshot  string
	Err       error // nil when Exit == 0
}

// Run executes the argv lines sequentially, streaming combined output to
// logw. Secrets stay out of argv output and logs.
func (p *Plan) Run(logw io.Writer, secrets SecretFunc) (*RunResult, error) {
	start := time.Now()
	res := &RunResult{}

	var tmpDir string
	if p.TmpDir != "" {
		d, err := os.MkdirTemp("", "haul-"+p.Job+"-")
		if err != nil {
			return nil, fmt.Errorf("create temp dir: %w", err)
		}
		tmpDir = d
		defer os.RemoveAll(tmpDir)
	}

	var allOut bytes.Buffer
	for i, line := range p.Argv {
		argv := line
		if p.TmpDir != "" {
			argv = replaceTmp(append([]string(nil), line...), tmpDir)
		}
		// internal haul step: zip pack (Go AES-256 writer, see zip.go)
		if argv[0] == HaulSelf && len(argv) > 3 && argv[1] == "zip-pack" {
			size, err := packZip(argv[3], argv[2], p.zipPassword)
			if err != nil {
				res.Exit = 1
				res.Err = fmt.Errorf("argv[%d] %v %v: %v (see log)", i, argv[0], argv[1], err)
				res.Duration = time.Since(start)
				fmt.Fprintln(logw, res.Err)
				return res, nil
			}
			res.Bytes = size
			fmt.Fprintf(logw, "zip-pack: packed %s (%d bytes, %s)\n", argv[3], size,
				map[bool]string{true: "AES-256", false: "no password"}[p.zipPassword != ""])
			continue
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		tee := io.MultiWriter(logw, &allOut)
		cmd.Stdout = tee
		cmd.Stderr = tee
		if p.Engine == "restic" && argv[0] == "restic" {
			for k, v := range p.Env {
				cmd.Env = append(os.Environ(), k+"="+v)
			}
		}
		err := cmd.Run()
		if err != nil {
			if _, isExit := err.(*exec.ExitError); !isExit {
				// binary missing or not executable
				res.Exit = 127
				res.Err = fmt.Errorf("argv[%d] %v: %w", i, argv[0], err)
				res.Duration = time.Since(start)
				return res, nil
			}
			res.Exit = 1
			res.Err = fmt.Errorf("argv[%d] failed: %v (see log)", i, argv[0])
			res.Duration = time.Since(start)
			return res, nil
		}
	}

	// zip: measure the produced archive size for the bytes field
	if p.Engine == "zip" && tmpDir != "" {
		for _, line := range p.Argv {
			for _, a := range line {
				if strings.HasSuffix(a, ".zip") && strings.Contains(a, TmpToken) {
					if fi, err := os.Stat(strings.ReplaceAll(a, TmpToken, tmpDir)); err == nil {
						res.Bytes = fi.Size()
					}
				}
			}
		}
	}

	res.Duration = time.Since(start)
	if res.Exit == 0 {
		res.Err = nil
		out := allOut.String()
		if b := ParseBytes(p.Engine, out); b > 0 {
			res.Bytes = b
		}
		res.Snapshot = ParseSnapshot(out)
	}
	return res, nil
}

var (
	rsyncBytesRe = regexp.MustCompile(`Total transferred file size:\s*([\d,]+)`)
	resticSnapRe = regexp.MustCompile(`snapshot ([0-9a-f]{8,64}) saved`)
	// restic 0.16: "processed 2 files, 113 B in 0:00" (dirs part may be absent)
	// restic 0.17+: "Summary: Backed up 2 Files, 113 B in 0:00"
	resticBytesRe = regexp.MustCompile(`(?i)(?:processed|backed up) \d+ files?(?:, \d+ dirs?)?, ([\d.]+) ?([KMG]i?)?B\b`)
)

// ParseBytes extracts a byte count from engine output (best effort).
func ParseBytes(engine, out string) int64 {
	var re *regexp.Regexp
	switch engine {
	case "rsync":
		re = rsyncBytesRe
	case "restic":
		re = resticBytesRe
	default:
		return 0
	}
	if m := re.FindStringSubmatch(out); m != nil {
		s := strings.ReplaceAll(m[1], ",", "")
		n, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0
		}
		if engine == "restic" && len(m[2]) > 0 {
			switch m[2][0] {
			case 'K', 'k':
				n *= 1024
			case 'M', 'm':
				n *= 1024 * 1024
			case 'G', 'g':
				n *= 1024 * 1024 * 1024
			}
		}
		return int64(n)
	}
	return 0
}

// ParseSnapshot extracts a restic snapshot id from output.
func ParseSnapshot(out string) string {
	if m := resticSnapRe.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}
