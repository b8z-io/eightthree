package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

const version = "1.0.0"

// How long Start waits for the head unit to answer on 192.168.42.1:2021. Overridable with
// --wait-seconds (used for bench tests without a car).
var waitForCarSeconds = 240

type LogEntry struct {
	Time string `json:"t"`
	Msg  string `json:"m"`
}

type PatchSite struct {
	Kind   string `json:"kind"`
	Offset int64  `json:"offset"`
	VA     uint64 `json:"va"`
	Old    string `json:"old"`
	New    string `json:"new"`
	From   int    `json:"from"`
	To     int    `json:"to"`
}

type HUInfo struct {
	Connected     bool        `json:"connected"`
	Kernel        string      `json:"kernel"`
	RemoteUIMD5   string      `json:"remoteui_md5"`
	RemoteUISize  int64       `json:"remoteui_size"`
	StockMD5      string      `json:"stock_md5"`
	BinaryState   string      `json:"binary_state"` // stock, patched, mixed, unsupported, unknown
	Bind          bool        `json:"bind"`
	Service       string      `json:"service"`
	AAPFiles      []string    `json:"aap_files"`
	AAPDisplayW   string      `json:"aap_display_width"`
	AAPScreenW    string      `json:"aap_screen_width"`
	AAPDensity    string      `json:"aap_density"`
	AAPPixel      string      `json:"aap_pixel_aspect"`
	TemplateState string      `json:"template_state"`
	Backup        bool        `json:"backup"`
	OrigBackup    bool        `json:"orig_backup"`
	Pairs         int         `json:"pairs"`
	Sites         []PatchSite `json:"sites,omitempty"`
	HelperMD5     string      `json:"-"`
	HelperPresent bool        `json:"helper_present"`
}

type PhoneInfo struct {
	SELinux   string `json:"selinux"`
	UDC       string `json:"udc"`
	Usb0MAC   string `json:"usb0_mac"`
	Gadget    string `json:"gadget"`
	NCMKernel string `json:"ncm_kernel"`
}

type State struct {
	Version    string     `json:"version"`
	Daemon     bool       `json:"daemon"`
	HelperRoot bool       `json:"helper_root"`
	Busy       bool       `json:"busy"`
	Stage      string     `json:"stage"` // idle, preparing, waiting_car, linking, acquiring, escalating, ready, applying, applied, reverting, restoring, error
	Message    string     `json:"message"`
	Error      string     `json:"error"`
	Session    bool       `json:"session"`
	Root       bool       `json:"root"`
	Link       bool       `json:"link"`
	GadgetUp   bool       `json:"gadget_up"`
	Applied    string     `json:"applied"` // none, test, persist, unknown
	CanRevert  bool       `json:"can_revert"`
	Next       string     `json:"next"`
	Tune       Tune       `json:"tune"`
	Recon      ReconInfo  `json:"recon"`
	HU         HUInfo     `json:"hu"`
	Phone      PhoneInfo  `json:"phone"`
	Logs       []LogEntry `json:"logs"`
	UpdatedAt  int64      `json:"updated_at"`
}

type Daemon struct {
	mu sync.Mutex

	st       State
	logs     []LogEntry
	logFile  *os.File
	workerCh chan string

	cancelMu   sync.Mutex
	cancelCh   chan struct{}
	cancelDone bool

	srv             *ChannelServer
	root            *ShellConn
	user            *ShellConn
	dhcpServer      *DHCPServer
	origSEL         string
	origUsbConfig   string
	stoppedServices []string
	restoreQ        bool
	sockPath        string
	uid             int
	tuneRollback    Tune
	tuneRollbackSet bool
}

func newDaemon(uid int, sockPath, logPath string) *Daemon {
	d := &Daemon{
		workerCh: make(chan string, 8),
		cancelCh: make(chan struct{}),
		sockPath: sockPath,
		uid:      uid,
	}
	d.st = State{
		Version: version,
		Daemon:  true,
		Stage:   "idle",
		Message: "Helper is ready. Start a car session when the phone is unplugged from the car.",
		Applied: "none",
		Next:    "start",
		Tune:    loadTune(),
		HU: HUInfo{
			BinaryState:   "unknown",
			Service:       "unknown",
			AAPFiles:      []string{},
			TemplateState: "unknown",
		},
	}
	if logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); err == nil {
			d.logFile = f
		}
	}
	d.refreshPhoneLocked()
	return d
}

func (d *Daemon) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	now := time.Now().Format("15:04:05")
	d.mu.Lock()
	d.logs = append(d.logs, LogEntry{Time: now, Msg: msg})
	if len(d.logs) > 700 {
		d.logs = d.logs[len(d.logs)-700:]
	}
	lf := d.logFile
	d.mu.Unlock()
	line := fmt.Sprintf("%s | %s\n", now, msg)
	if lf != nil {
		_, _ = lf.WriteString(line)
	}
}

func (d *Daemon) setStage(stage, msg string) {
	d.mu.Lock()
	d.st.Stage = stage
	d.st.Message = msg
	d.st.UpdatedAt = time.Now().Unix()
	d.mu.Unlock()
}

func (d *Daemon) setMessage(msg string) {
	d.mu.Lock()
	if d.st.Message != msg {
		d.st.Message = msg
		d.st.UpdatedAt = time.Now().Unix()
	}
	d.mu.Unlock()
}

func (d *Daemon) fail(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	d.logf("ERROR: %s", msg)
	d.mu.Lock()
	d.st.Stage = "error"
	d.st.Error = msg
	d.st.Message = msg
	d.st.Next = "start"
	d.st.UpdatedAt = time.Now().Unix()
	d.mu.Unlock()
}

func (d *Daemon) clearError() {
	d.mu.Lock()
	d.st.Error = ""
	d.mu.Unlock()
}

func (d *Daemon) newCancelChan() chan struct{} {
	d.cancelMu.Lock()
	defer d.cancelMu.Unlock()
	if d.cancelDone {
		d.cancelCh = make(chan struct{})
		d.cancelDone = false
	}
	return d.cancelCh
}

func (d *Daemon) requestCancel() {
	d.cancelMu.Lock()
	if !d.cancelDone {
		close(d.cancelCh)
		d.cancelDone = true
	}
	d.cancelMu.Unlock()
}

func (d *Daemon) cancelled(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// sleep waits for dur, returning false early on cancel.
func sleepCancel(dur time.Duration, ch <-chan struct{}) bool {
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ch:
		return false
	}
}

func (d *Daemon) refreshPhoneLocked() {
	p := &d.st.Phone
	p.SELinux = readTrim("/sys/fs/selinux/enforce")
	p.UDC = firstUDC()
	p.Usb0MAC = readTrim("/sys/class/net/usb0/address")
	if readTrim("/config/usb_gadget/ntg6/UDC") != "" {
		p.Gadget = "ntg6"
	} else if readTrim("/config/usb_gadget/g1/UDC") != "" {
		p.Gadget = "g1"
	} else {
		p.Gadget = ""
	}
	// Presence of the configfs NCM function directory is the practical capability check.
	if fileExists("/sys/module/libcomposite") || fileExists("/config/usb_gadget") {
		p.NCMKernel = "configfs"
	} else {
		p.NCMKernel = "missing"
	}
}

func (d *Daemon) snapshot() State {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refreshPhoneLocked()
	out := d.st
	out.Daemon = true
	out.HelperRoot = os.Geteuid() == 0
	out.Logs = append([]LogEntry(nil), d.logs...)
	if len(out.Logs) > 180 {
		out.Logs = out.Logs[len(out.Logs)-180:]
	}
	out.HU.AAPFiles = append([]string(nil), d.st.HU.AAPFiles...)
	out.HU.Sites = append([]PatchSite(nil), d.st.HU.Sites...)
	out.Recon.Sections = append([]ReconSection(nil), d.st.Recon.Sections...)
	return out
}

func (d *Daemon) mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"ok":false,"error":"json encode failed"}`)
	}
	return b
}

func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readFileString(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}
