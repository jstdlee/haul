// Package probe implements the layered remote reachability checks behind
// `haul remotes check`: ICMP ping (with TCP-22 fallback), TCP connects to
// the ssh / rsync / smb ports, ssh server banner, sftp subsystem
// negotiation, SMB2 dialect negotiation and the rsync greeting. Every
// probe runs with a short timeout, is independent of the others, and
// never panics on garbage responses.
package probe

import (
	"sync"
	"time"
)

// RemoteSpec is one remote to check. RsyncPort/SmbPort override the
// standard 873/445 ports (0 = default); tests use them to point the
// probes at local fake listeners.
type RemoteSpec struct {
	Name      string
	Host      string
	Port      int // ssh port
	User      string
	Key       string // path to private key (optional)
	RsyncPort int
	SmbPort   int
}

// rsyncPort returns the rsync daemon port to probe.
func (s RemoteSpec) rsyncPort() int {
	if s.RsyncPort != 0 {
		return s.RsyncPort
	}
	return 873
}

// smbPort returns the SMB port to probe.
func (s RemoteSpec) smbPort() int {
	if s.SmbPort != 0 {
		return s.SmbPort
	}
	return 445
}

// ICMPResult reports the reachability ping result. Method records which
// mechanism succeeded: "icmp" (privileged or unprivileged ICMP echo) or
// "tcp22" (TCP ping fallback when ICMP is forbidden or failed).
type ICMPResult struct {
	Status string  `json:"status"`           // ok | fail
	Method string  `json:"method,omitempty"` // icmp | tcp22
	RTTMS  float64 `json:"rtt_ms,omitempty"`
	Error  string  `json:"error,omitempty"`
}

// SFTPResult reports the sftp subsystem probe. "untested" carries a
// reason (host unreachable, no user/key configured, ssh probe failed).
type SFTPResult struct {
	Status string `json:"status"` // ok | fail | untested
	Reason string `json:"reason,omitempty"`
}

// Check is the machine-readable result of one remote check.
type Check struct {
	Remote     string          `json:"remote"`
	ICMP       ICMPResult      `json:"icmp"`
	TCP        map[string]bool `json:"tcp"` // keys: ssh, rsync, smb
	SSHBanner  string          `json:"ssh_banner"`
	SFTP       SFTPResult      `json:"sftp"`
	SmbDialect string          `json:"smb_dialect"`
	Errors     []string        `json:"errors"`
}

const defaultProbeTimeout = 3 * time.Second

// CheckRemote runs all probes for one remote and returns the layered
// result. Probes run in parallel; total wall time ≈ timeout.
func CheckRemote(spec RemoteSpec, timeout time.Duration) Check {
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	c := Check{Remote: spec.Name, TCP: map[string]bool{"ssh": false, "rsync": false, "smb": false}}
	c.Errors = []string{}
	addErr := func(prefix string, err error) {
		c.Errors = append(c.Errors, prefix+": "+err.Error())
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	run := func(f func()) {
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}

	// ICMP ping, TCP-22 fallback if ICMP is forbidden or fails.
	run(func() {
		rtt, err := pingICMP(spec.Host, timeout)
		mu.Lock()
		defer mu.Unlock()
		if err == nil {
			c.ICMP = ICMPResult{Status: "ok", Method: "icmp", RTTMS: ms(rtt)}
			return
		}
		addErr("icmp", err)
		tcpRTT, tcpErr := pingTCP(spec.Host, spec.Port, timeout)
		if tcpErr == nil {
			c.ICMP = ICMPResult{Status: "ok", Method: "tcp22", RTTMS: ms(tcpRTT)}
			return
		}
		c.ICMP = ICMPResult{Status: "fail", Method: "tcp22", Error: tcpErr.Error()}
	})

	// ssh: TCP + banner read
	run(func() {
		conn, err := dial(spec.Host, spec.Port, timeout)
		if err != nil {
			mu.Lock()
			addErr("ssh", err)
			mu.Unlock()
			return
		}
		defer conn.Close()
		mu.Lock()
		c.TCP["ssh"] = true
		mu.Unlock()
		banner, err := readSSHBanner(conn, timeout)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			c.SFTP.Status = "untested"
			c.SFTP.Reason = "ssh banner read failed: " + err.Error()
			addErr("ssh", err)
			return
		}
		c.SSHBanner = banner
	})

	// rsync: TCP + greeting
	run(func() {
		conn, err := dial(spec.Host, spec.rsyncPort(), timeout)
		if err != nil {
			return // rsync not exposed; TCP map stays false, no error noise
		}
		defer conn.Close()
		mu.Lock()
		c.TCP["rsync"] = true
		mu.Unlock()
		_, err = readRsyncGreeting(conn, timeout)
		if err != nil {
			mu.Lock()
			addErr("rsync", err)
			mu.Unlock()
		}
	})

	// smb: TCP 445 + SMB2 negotiate
	run(func() {
		conn, err := dial(spec.Host, spec.smbPort(), timeout)
		if err != nil {
			return
		}
		defer conn.Close()
		mu.Lock()
		c.TCP["smb"] = true
		mu.Unlock()
		dialect, err := negotiateSMB(conn, timeout)
		if err != nil {
			mu.Lock()
			addErr("smb", err)
			mu.Unlock()
			return
		}
		mu.Lock()
		c.SmbDialect = dialect
		mu.Unlock()
	})

	wg.Wait()

	// sftp: only meaningful when ssh is reachable and a key/user is configured.
	if !c.TCP["ssh"] {
		c.SFTP.Status = "untested"
		c.SFTP.Reason = "host:port unreachable or no ssh banner"
	} else if c.SFTP.Status == "" && (spec.User == "" || spec.Key == "") {
		c.SFTP.Status = "untested"
		c.SFTP.Reason = "no user/key configured for sftp probe"
	} else if c.SFTP.Status == "" && c.SSHBanner != "" {
		if err := probeSFTP(spec, timeout); err != nil {
			c.SFTP.Status = "fail"
			c.SFTP.Reason = err.Error()
		} else {
			c.SFTP.Status = "ok"
		}
	}
	return c
}

// Reachable reports whether at least one probe layer succeeded.
func (c Check) Reachable() bool {
	return c.ICMP.Status == "ok" || c.TCP["ssh"] || c.TCP["rsync"] || c.TCP["smb"]
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000.0 }
