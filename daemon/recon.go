package main

import (
	"strings"
	"time"
)

const (
	reconMaxPerSection = 12000
	reconMaxTotal      = 64000
)

type ReconSection struct {
	Name   string `json:"name"`
	Output string `json:"output"`
}

type ReconInfo struct {
	Running  bool           `json:"running"`
	LastRun  int64          `json:"last_run"`
	Sections []ReconSection `json:"sections,omitempty"`
	Error    string         `json:"error,omitempty"`
}

type reconCommand struct {
	name string
	cmd  string
}

// Fixed, read-only reconnaissance. Every command only reads /proc, /sys, /sys/class/net,
// /etc, /opt or /var listings and running process/service state; none writes, restarts,
// remounts, kills or changes any configuration. Output is capped per section and in total.
var reconCommands = []reconCommand{
	{
		name: "Identity & kernel",
		cmd:  `uname -a; echo; id; echo; hostname 2>/dev/null || true; echo; cat /etc/os-release 2>/dev/null || true; echo; cat /proc/version 2>/dev/null; echo; cat /proc/cmdline 2>/dev/null; echo; uptime 2>/dev/null || true`,
	},
	{
		name: "Network interfaces, routes & listeners",
		cmd:  `(ip addr 2>/dev/null || ifconfig -a 2>/dev/null || cat /proc/net/dev 2>/dev/null) | head -80; echo ---ROUTES; (ip route 2>/dev/null || route -n 2>/dev/null || cat /proc/net/route 2>/dev/null) | head -40; echo ---LISTEN; (ss -lntup 2>/dev/null || netstat -lntup 2>/dev/null || cat /proc/net/tcp 2>/dev/null) | head -70; echo ---NEIGH; (ip neigh 2>/dev/null || cat /proc/net/arp 2>/dev/null) | head -30`,
	},
	{
		name: "Link details & vehicle-bus hints",
		cmd:  `ls /sys/class/net 2>/dev/null; echo ---DETAILS; (ip -details link show 2>/dev/null || true) | head -120; echo ---CAN-DEV; ls -l /dev/can* /dev/socket* 2>/dev/null | head -40; echo ---CAN-PROC; cat /proc/net/can/rcvlist_all 2>/dev/null | head -30; echo ---USB; ls /sys/bus/usb/devices 2>/dev/null | head -30`,
	},
	{
		name: "Processes",
		cmd:  `(ps -eo pid,ppid,user,comm,args 2>/dev/null || ps w 2>/dev/null || ps 2>/dev/null) | head -140`,
	},
	{
		name: "Systemd services & timers",
		cmd:  `systemctl list-units --type=service --state=running --no-pager --no-legend 2>/dev/null | head -100; echo ---TIMERS; systemctl list-timers --no-pager --no-legend 2>/dev/null | head -30`,
	},
	{
		name: "Mounts & configuration directories",
		cmd:  `cat /proc/mounts 2>/dev/null | head -80; echo ---DIRS; ls -la /opt /var/opt /var/opt/swmp /var/opt/swmp/mbtk 2>/dev/null | head -120; echo ---AA-CONFIG; ls -la /var/opt/remoteui/configuration/AndroidAuto /opt/remoteui/etc/configuration/AndroidAuto 2>/dev/null | head -60; echo ---CAPTURE; ls -lt /var/opt/swmp/mbtk/aa_capture 2>/dev/null | head -20`,
	},
	{
		name: "Service & vehicle-daemon hints",
		cmd:  `ls /opt /var/opt 2>/dev/null | head -120; echo ---BIN; ls /usr/bin /bin 2>/dev/null | grep -iE 'can|dbc|someip|dlt|dbus|systemd|vehicle|mbux|remote|diag' | head -100; echo ---PROC-CMD; for p in /proc/[0-9]*; do c=$(tr '\000' ' ' < $p/cmdline 2>/dev/null); [ -n "$c" ] && echo "${p#/proc/} $c"; done | grep -iE 'mbux|remote|vehicle|can|diag|dlt|nav|hmi|audio|telephony|dbus|daemon' | head -120`,
	},
}

func capReconOutput(s string) string {
	if len(s) > reconMaxPerSection {
		return s[:reconMaxPerSection] + "\n… (truncated)"
	}
	return s
}

func (d *Daemon) doRecon() {
	d.clearError()
	root := d.ensureRoot(8 * time.Second)
	if root == nil {
		d.fail("No root channel. Start a car session first, then run reconnaissance.")
		return
	}
	prev := d.snapshot()
	prevStage := prev.Stage
	if prevStage == "" || prevStage == "error" || prevStage == "recon" {
		prevStage = "ready"
	}

	d.mu.Lock()
	d.st.Recon = ReconInfo{Running: true, Sections: prev.Recon.Sections}
	d.st.Stage = "recon"
	d.st.Message = "Running read-only head-unit reconnaissance…"
	d.st.Error = ""
	d.st.UpdatedAt = time.Now().Unix()
	d.mu.Unlock()
	d.logf("Starting read-only head-unit reconnaissance (no changes will be made)")

	sections := make([]ReconSection, 0, len(reconCommands))
	total := 0
	for _, rc := range reconCommands {
		if d.cancelled(d.newCancelChan()) {
			d.mu.Lock()
			d.st.Recon = ReconInfo{Running: false, Error: "cancelled", LastRun: time.Now().Unix()}
			d.st.Stage = prevStage
			d.st.Message = "Reconnaissance cancelled."
			d.mu.Unlock()
			return
		}
		out, err := root.Exec(rc.cmd, 20*time.Second)
		out = strings.TrimSpace(out)
		if err != nil && out == "" {
			out = "(unavailable: " + err.Error() + ")"
		}
		out = capReconOutput(out)
		if total+len(out) > reconMaxTotal {
			remain := reconMaxTotal - total
			if remain > 0 {
				sections = append(sections, ReconSection{Name: rc.name, Output: out[:remain] + "\n… (overall cap)"})
			}
			break
		}
		sections = append(sections, ReconSection{Name: rc.name, Output: out})
		total += len(out)
	}

	applied := prev.Applied
	msg := "Recon complete (read-only). Nothing on the head unit was changed."
	next := "apply"
	if applied == "persist" {
		msg = "Recon complete (read-only). Permanent fullscreen patch still installed; nothing was changed."
		next = "done"
	} else if applied == "test" {
		msg = "Recon complete (read-only). Test patch still active; nothing was changed."
		next = "verify"
	}

	d.mu.Lock()
	d.st.Recon = ReconInfo{
		Running:  false,
		LastRun:  time.Now().Unix(),
		Sections: sections,
	}
	d.st.Stage = prevStage
	d.st.Message = msg
	d.st.Next = next
	d.st.Error = ""
	d.st.UpdatedAt = time.Now().Unix()
	d.mu.Unlock()
	d.logf("Recon complete: %d sections, %d bytes of read-only output", len(sections), total)
}
