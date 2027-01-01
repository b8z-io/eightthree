package main

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	uid := -1
	sockPath := "/data/local/tmp/ntg6d.sock"
	logPath := "/data/local/tmp/ntg6d.log"
	background := false
	dhcpOnly := false
	ctlMode := false
	ctlCmd := "STATE"

	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--uid":
			if i+1 < len(args) {
				i++
				uid, _ = strconv.Atoi(args[i])
			}
		case "--socket":
			if i+1 < len(args) {
				i++
				sockPath = args[i]
			}
		case "--log":
			if i+1 < len(args) {
				i++
				logPath = args[i]
			}
		case "--wait-seconds":
			if i+1 < len(args) {
				i++
				if n, err := strconv.Atoi(args[i]); err == nil && n > 0 {
					waitForCarSeconds = n
				}
			}
		case "--background":
			background = true
		case "--dhcp-only":
			dhcpOnly = true
		case "--ctl":
			ctlMode = true
			if i+1 < len(args) {
				ctlCmd = strings.Join(args[i+1:], " ")
				i = len(args)
			}
		case "--version":
			fmt.Println("ntg6d", version)
			return
		}
	}
	if background {
		daemonize(logPath)
	}
	if dhcpOnly {
		// Bench/diagnostic mode: just run the DHCP responder on usb0 (used to test a live session
		// started by an older helper).
		d := newDaemon(-1, "", logPath)
		d.startDHCPServer()
		if d.dhcpServer == nil {
			os.Exit(1)
		}
		select {}
	}
	if ctlMode {
		runCtl(sockPath, ctlCmd)
		return
	}

	d := newDaemon(uid, sockPath, logPath)
	if os.Geteuid() != 0 {
		d.fail("The phone helper must run as root (start it with tools/install.sh over adb).")
	} else {
		d.logf("EightThree helper %s starting (pid %d, uid %d)", version, os.Getpid(), os.Geteuid())
		d.logf("Phone: kernel %s, UDC %s, SELinux %s", readTrim("/proc/sys/kernel/osrelease"), firstUDC(), readTrim("/sys/fs/selinux/enforce"))
		// The app connects to the helper through a Unix socket in /data/local/tmp. Under
		// LineageOS enforcing SELinux that connect is denied for untrusted_app, so the helper
		// runs permissive for its lifetime and restores the original mode on exit.
		d.enterPermissive()
	}

	go d.worker()
	go d.cleanupStaleGadgetOnStart()

	ln, err := listenUnix(sockPath, uid)
	if err != nil {
		fatalf("cannot listen on %s: %v", sockPath, err)
	}
	d.logf("Control socket ready: %s", sockPath)

	sig := make(chan os.Signal, 2)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		d.logf("Helper stopping — restoring phone USB")
		d.requestCancel()
		d.stopSession()
		d.restoreUSB(true)
		d.restoreSelinux()
		_ = ln.Close()
		// Do not unlink the socket path here: a replacement daemon may already have created a
		// new socket at the same path during a restart. Startup removes any stale path itself.
		os.Exit(0)
	}()

	for {
		c, err := ln.Accept()
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Temporary() {
				continue
			}
			if strings.Contains(err.Error(), "use of closed") {
				return
			}
			d.logf("accept error: %v", err)
			continue
		}
		go d.serveConn(c)
	}
}

func runCtl(sockPath, cmd string) {
	c, err := net.DialTimeout("unix", sockPath, 3*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ctl: %v\n", err)
		os.Exit(1)
	}
	defer c.Close()
	_, _ = c.Write([]byte(cmd + "\n"))
	line, err := bufio.NewReaderSize(c, 1<<20).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		fmt.Fprintf(os.Stderr, "ctl read: %v\n", err)
		os.Exit(1)
	}
	_, _ = os.Stdout.Write(line)
}

func daemonize(logPath string) {
	// Re-exec ourselves detached from the adb shell with stdio redirected. This is best-effort;
	// tools/install.sh also uses nohup/setsid.
	exe, _ := os.Executable()
	devnull, _ := os.OpenFile("/dev/null", os.O_RDWR, 0)
	lf, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	attr := &os.ProcAttr{
		Dir:   "/",
		Env:   append(os.Environ(), "NTG6_DAEMONIZED=1"),
		Files: []*os.File{devnull, lf, lf},
		Sys:   &syscall.SysProcAttr{Setsid: true},
	}
	args := []string{}
	for i, a := range os.Args {
		if i > 0 && a == "--background" {
			continue
		}
		args = append(args, a)
	}
	_, _ = os.StartProcess(exe, args, attr)
	os.Exit(0)
}

func listenUnix(path string, uid int) (net.Listener, error) {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		return nil, err
	}
	if uid >= 0 {
		_ = os.Chown(path, uid, uid)
	}
	return ln, nil
}

func (d *Daemon) serveConn(c net.Conn) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 4096), 64*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		resp := d.handleCommand(line)
		_, _ = c.Write(append(resp, '\n'))
	}
}

func (d *Daemon) handleCommand(line string) []byte {
	fields := strings.Fields(line)
	cmd := strings.ToUpper(fields[0])
	reply := func(ok bool, msg string) []byte {
		m := map[string]any{"ok": ok}
		if msg != "" {
			m["error"] = msg
		}
		return d.mustJSON(m)
	}
	switch cmd {
	case "PING":
		return d.mustJSON(map[string]any{"ok": true, "version": version, "pid": os.Getpid(), "root": os.Geteuid() == 0})
	case "STATE":
		return d.mustJSON(d.snapshot())
	case "PULLHU":
		// Development helper: pull a head-unit file to /data/local/tmp on the phone in chunks
		// (base64 over the root shell) so it can be analysed off-device.
		if len(fields) < 2 {
			return reply(false, "usage: PULLHU <hu-path>")
		}
		root := d.ensureRoot(8 * time.Second)
		if root == nil {
			return reply(false, "no root channel")
		}
		huPath := fields[1]
		szOut, err := root.Exec("wc -c < "+sq(huPath)+" 2>/dev/null", 10*time.Second)
		if err != nil {
			return reply(false, "stat: "+err.Error())
		}
		size, err := strconv.ParseInt(strings.TrimSpace(szOut), 10, 64)
		if err != nil || size < 0 {
			return reply(false, "cannot stat "+huPath+": "+truncate(strings.TrimSpace(szOut), 120))
		}
		local := filepath.Join("/data/local/tmp", "hu_"+filepath.Base(huPath))
		f, err := os.Create(local)
		if err != nil {
			return reply(false, "create local: "+err.Error())
		}
		const chunk = 384 * 1024
		var off int64
		for off < size {
			n := int64(chunk)
			if size-off < n {
				n = size - off
			}
			cmd := fmt.Sprintf("dd if=%s bs=1 skip=%d count=%d 2>/dev/null | base64", sq(huPath), off, n)
			out, err := root.Exec(cmd, 90*time.Second)
			if err != nil {
				_ = f.Close()
				return reply(false, fmt.Sprintf("pull chunk at %d: %v", off, err))
			}
			var clean strings.Builder
			for _, line := range strings.Split(out, "\n") {
				line = strings.TrimSpace(line)
				ok := line != ""
				for _, r := range line {
					if !(r >= 'A' && r <= 'Z') && !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '+' && r != '/' && r != '=' {
						ok = false
						break
					}
				}
				if ok {
					clean.WriteString(line)
				}
			}
			raw, derr := base64.StdEncoding.DecodeString(clean.String())
			if derr != nil {
				_ = f.Close()
				return reply(false, fmt.Sprintf("decode chunk at %d: %v", off, derr))
			}
			if int64(len(raw)) != n {
				_ = f.Close()
				return reply(false, fmt.Sprintf("short chunk at %d: got %d want %d", off, len(raw), n))
			}
			if _, werr := f.Write(raw); werr != nil {
				_ = f.Close()
				return reply(false, "write local: "+werr.Error())
			}
			off += n
		}
		_ = f.Close()
		return d.mustJSON(map[string]any{"ok": true, "path": local, "size": size})
	case "EXEC":
		// Diagnostic helper for development: run a shell command on the live head-unit root
		// channel and return its output. The app UI does not use this.
		cmdStr := strings.TrimSpace(line[len(fields[0]):])
		root := d.ensureRoot(8 * time.Second)
		if root == nil {
			return reply(false, "no root channel")
		}
		out, err := root.Exec(cmdStr, 60*time.Second)
		if err != nil {
			return d.mustJSON(map[string]any{"ok": false, "error": err.Error(), "output": out})
		}
		return d.mustJSON(map[string]any{"ok": true, "output": out})
	case "CLEAR_LOGS":
		d.mu.Lock()
		d.logs = nil
		d.mu.Unlock()
		return reply(true, "")
	case "CANCEL":
		d.logf("Cancel requested by phone UI")
		d.requestCancel()
		return reply(true, "")
	case "START":
		if err := d.enqueue("start", false); err != nil {
			return reply(false, err.Error())
		}
		return reply(true, "")
	case "PROBE":
		if err := d.enqueue("probe", false); err != nil {
			return reply(false, err.Error())
		}
		return reply(true, "")
	case "APPLY":
		mode := "test"
		if len(fields) > 1 {
			mode = strings.ToLower(fields[1])
		}
		if mode != "test" && mode != "persist" {
			return reply(false, "APPLY mode must be test or persist")
		}
		if err := d.enqueue("apply:"+mode, false); err != nil {
			return reply(false, err.Error())
		}
		return reply(true, "")
	case "REVERT":
		if err := d.enqueue("revert", false); err != nil {
			return reply(false, err.Error())
		}
		return reply(true, "")
	case "RECON":
		if d.rootConn() == nil {
			return reply(false, "No root channel. Start a car session first, then run reconnaissance.")
		}
		if err := d.enqueue("recon", false); err != nil {
			return reply(false, err.Error())
		}
		return reply(true, "")
	case "TUNE":
		if len(fields) < 2 {
			return reply(false, "usage: TUNE <touch|aac|density>=<value>")
		}
		key, val := fields[1], ""
		if eq := strings.IndexByte(key, '='); eq > 0 {
			key, val = key[:eq], key[eq+1:]
		} else if len(fields) >= 3 {
			val = fields[2]
		} else {
			return reply(false, "usage: TUNE <touch|aac|density>=<value>")
		}
		cur := d.getTune()
		next, err := parseTuneUpdate(cur, key, val)
		if err != nil {
			return reply(false, err.Error())
		}
		d.mu.Lock()
		if d.st.Busy {
			msg := d.st.Message
			d.mu.Unlock()
			return reply(false, "helper is busy: "+msg)
		}
		d.tuneRollback = cur
		d.tuneRollbackSet = true
		d.mu.Unlock()
		if err := saveTune(next); err != nil {
			return reply(false, "save tuning: "+err.Error())
		}
		d.setTune(next)
		d.logf("Tune changed: %s=%s (touch=%s, aac=%v, density=%s)",
			key, val, next.TouchMode, next.AAC, next.Density)
		if err := d.enqueue("tune", false); err != nil {
			_ = saveTune(cur)
			d.setTune(cur)
			d.mu.Lock()
			d.tuneRollbackSet = false
			d.mu.Unlock()
			return reply(false, err.Error())
		}
		return reply(true, "")
	case "RESTORE", "STOP":
		d.logf("Stop / restore requested by phone UI")
		d.requestCancel()
		if err := d.enqueue("restore", true); err != nil && !strings.Contains(err.Error(), "already") {
			return reply(false, err.Error())
		}
		return reply(true, "")
	default:
		return reply(false, "unknown command: "+cmd)
	}
}

// enqueue marks the helper busy before the worker wakes, so two rapid UI taps cannot queue two
// conflicting operations.
func (d *Daemon) enqueue(act string, force bool) error {
	d.mu.Lock()
	if act == "restore" {
		if d.restoreQ {
			d.mu.Unlock()
			return fmt.Errorf("restore already queued")
		}
		d.restoreQ = true
		d.st.Busy = true
		d.st.UpdatedAt = 1
		d.mu.Unlock()
		d.workerCh <- act
		return nil
	}
	if d.st.Busy {
		msg := d.st.Message
		d.mu.Unlock()
		return fmt.Errorf("helper is busy: %s", msg)
	}
	d.st.Busy = true
	d.st.Error = ""
	d.st.UpdatedAt = 1
	d.mu.Unlock()
	d.workerCh <- act
	return nil
}

func (d *Daemon) worker() {
	for act := range d.workerCh {
		if act != "restore" {
			d.resetCancel()
		}
		d.logf("Action: %s", act)
		switch {
		case act == "start":
			d.doStart()
		case act == "probe":
			d.doProbeHU()
		case strings.HasPrefix(act, "apply:"):
			d.doApply(strings.TrimPrefix(act, "apply:"))
		case act == "tune":
			d.doTune()
		case act == "recon":
			d.doRecon()
		case act == "revert":
			d.doRevert()
		case act == "restore":
			d.stopSession()
			d.restoreUSB(true)
		}
		d.mu.Lock()
		if act == "restore" {
			d.restoreQ = false
			d.st.Busy = false
		} else if !d.restoreQ {
			d.st.Busy = false
		}
		d.st.UpdatedAt = 1
		d.mu.Unlock()
	}
}

func (d *Daemon) resetCancel() {
	d.cancelMu.Lock()
	if d.cancelDone {
		d.cancelCh = make(chan struct{})
		d.cancelDone = false
	}
	d.cancelMu.Unlock()
}

func (d *Daemon) rootConn() *ShellConn {
	d.mu.Lock()
	cur, srv := d.root, d.srv
	if cur != nil && !cur.Closed() {
		d.mu.Unlock()
		return cur
	}
	d.mu.Unlock()
	// The head-unit root loop redials :4004 every ~5s. ChannelServer accepts the fresh
	// connection into srv.root; pick it up here so callers do not keep using a dead socket.
	// Do not hold d.mu while calling srv.Root(): identify() logs while holding srv.mu.
	if srv != nil {
		if r := srv.Root(); r != nil {
			d.mu.Lock()
			d.root = r
			d.st.Root = true
			d.mu.Unlock()
			return r
		}
	}
	return nil
}

// ensureRoot returns the live root channel, waiting briefly for the head unit's redial loop
// if the previous connection just dropped.
func (d *Daemon) ensureRoot(timeout time.Duration) *ShellConn {
	if r := d.rootConn(); r != nil {
		return r
	}
	d.mu.Lock()
	srv := d.srv
	d.mu.Unlock()
	if srv == nil {
		return nil
	}
	if r := srv.WaitRoot(timeout); r != nil {
		d.setRootConn(r)
		return r
	}
	return nil
}

func (d *Daemon) setRootConn(s *ShellConn) {
	d.mu.Lock()
	d.root = s
	if s != nil {
		d.st.Root = true
	}
	d.mu.Unlock()
}

func (d *Daemon) setUserConn(s *ShellConn) {
	d.mu.Lock()
	d.user = s
	d.mu.Unlock()
}

func (d *Daemon) setSrv(s *ChannelServer) {
	d.mu.Lock()
	d.srv = s
	d.mu.Unlock()
}

func (d *Daemon) stopSession() {
	d.mu.Lock()
	srv := d.srv
	root := d.root
	user := d.user
	dhcp := d.dhcpServer
	d.srv, d.root, d.user, d.dhcpServer = nil, nil, nil, nil
	d.st.Session = false
	d.st.Root = false
	d.st.Link = false
	d.mu.Unlock()
	if dhcp != nil {
		dhcp.Close()
	}
	if srv != nil {
		srv.Close()
	}
	if root != nil {
		root.Close()
	}
	if user != nil {
		user.Close()
	}
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "ntg6d: "+format+"\n", args...)
	os.Exit(1)
}
