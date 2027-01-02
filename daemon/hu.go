package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	remoteUIPath = "/opt/remoteui/bin/RemoteUI"
	fsBackupDir  = "/var/opt/swmp/mbtk/fs"
	origBackup   = fsBackupDir + "/RemoteUI.orig"
	aapDir       = "/var/opt/remoteui/configuration/AndroidAuto"
	aapINIPath   = aapDir + "/aap.ini"
	aap39Path    = aapDir + "/aap39.ini"
	optAapPath   = "/opt/remoteui/etc/configuration/AndroidAuto/aap.ini"
	aapBak       = fsBackupDir + "/ntg6_aap.ini.bak"
	aap39Bak     = fsBackupDir + "/ntg6_aap39.ini.bak"
	optAapBak    = fsBackupDir + "/ntg6_opt_aap.ini.bak"
	helperPath   = "/tmp/ntg6_rui"
)

func screenInfo1080Block(tune Tune) string {
	density, actualDensity := densityValues(normalizeTune(tune).Density)
	return "[ScreenInfo1080]\n" +
		"screenWidth=1920\n" +
		"screenHeight=1080\n" +
		"fpsMax=60\n" +
		"density=" + density + "\n" +
		"actualDensity=" + actualDensity + "\n" +
		"decoderAdditionalDepth=0\n" +
		"pixelAspectRatio=1.0\n" +
		"horizontalMargin=0\n" +
		"verticalMargin=360\n"
}

func densityValues(mode string) (density, actual string) {
	switch mode {
	case "compact":
		return "200", "180"
	case "large":
		return "280", "220"
	default:
		return "240", "200"
	}
}

// wantedAAPValue is section-aware. Both normal screen profiles are forced to 1920x720, while
// the hidden ScreenInfo1080 profile advertised to Android Auto is 1920x1080 with a 360-row
// vertical margin so the phone renders a 1920x720 UI centred inside a 1080p frame. libconn_aap
// has code for exactly this profile; without the margin, AA would render a 16:9 image.
func wantedAAPValue(section, key string, tune Tune) (string, bool) {
	tune = normalizeTune(tune)
	density, actualDensity := densityValues(tune.Density)
	switch key {
	case "screenWidth", "displayWidth":
		return "1920", true
	case "density":
		return density, true
	case "actualDensity":
		return actualDensity, true
	case "pixelAspectRatio":
		return "1.0", true
	case "displayHeight":
		return "720", true
	case "screenHeight":
		if section == "ScreenInfo1080" {
			return "1080", true
		}
		return "720", true
	case "verticalMargin":
		if section == "ScreenInfo1080" {
			return "360", true
		}
		return "0", true
	case "horizontalMargin":
		return "0", true
	case "tsWidth":
		if section == "TouchScreenInfo" {
			if tune.TouchMode == "display" {
				return "1920", true
			}
			return "1280", true
		}
	case "tsHeight":
		if section == "TouchScreenInfo" {
			return "720", true
		}
	case "enableAACSupport":
		if section == "Generic" {
			if tune.AAC {
				return "true", true
			}
			return "false", true
		}
	}
	return "", false
}

type helperScan struct {
	ok    bool
	state string
	pairs int
	sites []PatchSite
	raw   string
}

func parseHelperScan(out string) helperScan {
	hs := helperScan{state: "unsupported", raw: out}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "RESULT=OK":
			hs.ok = true
		case strings.HasPrefix(line, "STATE="):
			hs.state = strings.ToLower(strings.TrimPrefix(line, "STATE="))
		case strings.HasPrefix(line, "PAIRS="):
			hs.pairs, _ = strconv.Atoi(strings.TrimPrefix(line, "PAIRS="))
		case strings.HasPrefix(line, "SITE "), strings.HasPrefix(line, "WSITE "):
			s := PatchSite{}
			for _, kv := range strings.Fields(line)[1:] {
				p := strings.SplitN(kv, "=", 2)
				if len(p) != 2 {
					continue
				}
				switch p[0] {
				case "off":
					s.Offset, _ = strconv.ParseInt(p[1], 10, 64)
				case "va":
					s.VA, _ = strconv.ParseUint(p[1], 0, 64)
				case "kind":
					s.Kind = p[1]
				case "old":
					s.Old = p[1]
				case "new":
					s.New = p[1]
				case "from":
					s.From, _ = strconv.Atoi(p[1])
				case "to":
					s.To, _ = strconv.Atoi(p[1])
				}
			}
			if s.Kind != "" {
				hs.sites = append(hs.sites, s)
			}
		}
	}
	if !hs.ok || hs.state == "unsupported" {
		hs.ok = false
		hs.state = "unsupported"
	}
	return hs
}

func (d *Daemon) ensureHelper(root *ShellConn) error {
	want := md5hex(assetBytes("rui_helper"))
	got, err := root.MD5(helperPath)
	if err == nil && got == want {
		return nil
	}
	d.logf("Staging head-unit resolution helper (%d bytes)", len(assetBytes("rui_helper")))
	_, err = root.PushFile(helperPath, assetBytes("rui_helper"), "755", 30*time.Second)
	if err != nil {
		return fmt.Errorf("stage helper: %w", err)
	}
	return nil
}

func (d *Daemon) scanRemoteUI(root *ShellConn) helperScan {
	out, err := root.Exec(helperPath+" scan "+sq(remoteUIPath)+" 2>&1", 30*time.Second)
	if err != nil {
		return helperScan{state: "unsupported", raw: err.Error()}
	}
	return parseHelperScan(out)
}

func parseGrepValue(out string, key string, last bool) string {
	re := regexp.MustCompile(`(?m)^(?:[0-9]+:)?[ \t]*` + regexp.QuoteMeta(key) + `[ \t]*=[ \t]*([^\r\n]+)`)
	ms := re.FindAllStringSubmatch(out, -1)
	if len(ms) == 0 {
		return ""
	}
	idx := 0
	if last {
		idx = len(ms) - 1
	}
	return strings.TrimSpace(ms[idx][1])
}

// probeHU refreshes the read-only head-unit state. It is safe to call at any time the root
// channel is alive. When updateStage is true it also sets the final UI stage/message.
func (d *Daemon) probeHU(updateStage bool) (HUInfo, error) {
	root := d.rootConn()
	info := HUInfo{
		Connected:     true,
		BinaryState:   "unknown",
		Service:       "unknown",
		AAPFiles:      []string{},
		TemplateState: "unknown",
	}
	if root == nil {
		return info, fmt.Errorf("no root channel")
	}
	if err := d.ensureHelper(root); err != nil {
		return info, err
	}
	info.HelperPresent = true

	// Basic identity / kernel.
	if out, err := root.Exec("uname -a 2>/dev/null; echo; id", 15*time.Second); err == nil {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) > 0 {
			info.Kernel = truncate(strings.TrimSpace(lines[0]), 120)
		}
	}
	// RemoteUI identity + bind + service.
	if out, err := root.Exec("md5sum "+remoteUIPath+" 2>/dev/null; wc -c < "+remoteUIPath+" 2>/dev/null", 25*time.Second); err == nil {
		if m := md5re.FindString(out); m != "" {
			info.RemoteUIMD5 = m
		}
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if n, e := strconv.ParseInt(line, 10, 64); e == nil && n > 0 {
				info.RemoteUISize = n
			}
		}
	}
	if out, err := root.Exec("grep -i 'remoteui/bin/RemoteUI' /proc/mounts 2>/dev/null || true", 10*time.Second); err == nil {
		info.Bind = strings.Contains(out, "remoteui/bin/RemoteUI")
	}
	if out, err := root.Exec("pidof RemoteUI 2>/dev/null || true; systemctl is-active remoteui.service 2>&1 || true", 10*time.Second); err == nil {
		if pid := firstLine(out); pid != "" {
			// pidof prints a PID when RemoteUI is alive; otherwise fall through to systemctl's state.
			if _, e := strconv.Atoi(pid); e == nil {
				info.Service = "active (pid " + pid + ")"
			} else {
				info.Service = pid
			}
		}
	}
	if out, err := root.Exec("md5sum "+origBackup+" 2>/dev/null || true", 20*time.Second); err == nil {
		if m := md5re.FindString(out); m != "" {
			info.OrigBackup = true
			info.StockMD5 = m
		}
	}
	if info.StockMD5 == "" {
		info.StockMD5 = info.RemoteUIMD5
	}

	// AA config files.
	if out, err := root.Exec("ls -1 "+aapDir+" 2>/dev/null || true", 10*time.Second); err == nil {
		for _, l := range strings.Split(out, "\n") {
			l = strings.TrimSpace(l)
			if l != "" {
				info.AAPFiles = append(info.AAPFiles, l)
			}
		}
	}
	cats := "for f in " + aapINIPath + " " + aap39Path + "; do if [ -f \"$f\" ]; then echo __FILE__$f; cat \"$f\"; fi; done"
	runOut, _ := root.Exec(cats, 20*time.Second)
	if strings.Contains(runOut, "__FILE__") {
		// aap39.ini is the version-suffixed runtime file; let it win by reading the last occurrence.
		info.AAPDisplayW = parseGrepValue(runOut, "displayWidth", true)
		info.AAPScreenW = parseGrepValue(runOut, "screenWidth", true)
		info.AAPDensity = parseGrepValue(runOut, "density", true)
		info.AAPPixel = parseGrepValue(runOut, "pixelAspectRatio", true)
	}
	if out, err := root.Exec("if [ -f "+optAapPath+" ]; then echo __Y__; cat "+optAapPath+"; else echo __N__; fi", 15*time.Second); err == nil {
		if strings.Contains(out, "__N__") {
			info.TemplateState = "missing"
		} else {
			tw := parseGrepValue(out, "displayWidth", true)
			tp := parseGrepValue(out, "pixelAspectRatio", true)
			if tw == "1920" && tp == "1.0" {
				info.TemplateState = "patched"
			} else {
				info.TemplateState = "stock"
			}
		}
	}
	// Backups (either our RemoteUI.orig or one of our INI backups).
	bkOut, _ := root.Exec("ls -1 "+fsBackupDir+" 2>/dev/null || true", 10*time.Second)
	info.Backup = info.OrigBackup || strings.Contains(bkOut, "ntg6_aap")
	info.OrigBackup = info.OrigBackup || strings.Contains(bkOut, "RemoteUI.orig")

	// Binary scan.
	hs := d.scanRemoteUI(root)
	info.BinaryState = hs.state
	info.Pairs = hs.pairs
	// Show only sites that would change (or all if patched) to keep the UI compact.
	for _, s := range hs.sites {
		if s.Old != s.New || hs.state != "patched" {
			info.Sites = append(info.Sites, s)
		}
	}

	// Derive the applied state.
	applied := "none"
	canRevert := info.Bind
	switch {
	case info.Bind:
		applied = "test"
	case hs.state == "patched":
		applied = "persist"
		canRevert = true
	case hs.state == "unsupported" && info.RemoteUIMD5 != "" && info.OrigBackup && info.RemoteUIMD5 != info.StockMD5:
		applied = "unknown"
		canRevert = true
	}
	// Runtime INI changes without a binary patch still count as modified.
	if applied == "none" && (info.AAPDisplayW == "1920" || info.TemplateState == "patched") {
		applied = "unknown"
		canRevert = true
	}
	if strings.Contains(bkOut, "ntg6_") {
		canRevert = true
	}

	d.mu.Lock()
	d.st.HU = info
	d.st.Applied = applied
	d.st.CanRevert = canRevert
	d.mu.Unlock()

	if updateStage {
		d.mu.Lock()
		d.st.Stage = "ready"
		d.st.Error = ""
		d.st.Next = "apply"
		switch {
		case applied == "test":
			d.st.Message = "Test patch is active on the car. Restore phone USB, plug in normally and check Android Auto. Start a new session to keep it permanently."
			d.st.Next = "verify"
		case applied == "persist":
			d.st.Message = "Permanent fullscreen patch is installed. Restore phone USB and reconnect for Android Auto."
			d.st.Next = "done"
		case hs.state == "unsupported":
			d.st.Message = "Connected, but this RemoteUI build is not recognised. Nothing was changed."
			d.st.Next = "unsupported"
		default:
			d.st.Message = "Head unit inspected. Stock RemoteUI and Android Auto config found — ready to enable fullscreen."
			d.st.Next = "apply"
		}
		d.st.UpdatedAt = time.Now().Unix()
		d.mu.Unlock()
		d.logf("Inspection: RemoteUI md5=%s size=%d, binary=%s, pairs=%d, bind=%v, AA displayWidth=%q, applied=%s",
			info.RemoteUIMD5, info.RemoteUISize, info.BinaryState, info.Pairs, info.Bind, info.AAPDisplayW, applied)
	}
	return info, nil
}

func (d *Daemon) doProbeHU() {
	if d.ensureRoot(8*time.Second) == nil {
		d.fail("No root channel to the head unit.")
		return
	}
	if _, err := d.probeHU(true); err != nil {
		if d.cancelled(d.newCancelChan()) {
			return
		}
		d.fail("Inspection failed: %v", err)
	}
}

// ---------- INI patching (phone-side, written back with cat to keep inode/owner/mode) ----------

var iniKeyRe = regexp.MustCompile(`^([ \t]*)([A-Za-z0-9_]+)([ \t]*=[ \t]*)(.*?)(\r?\n)?$`)

var sectionRe = regexp.MustCompile(`^[ \t]*\[([^\]]+)\]`)

// patchAAPContent rewrites the known Android Auto geometry fields and adds the hidden
// [ScreenInfo1080] profile (1920x1080, verticalMargin=360) when add1080 is set. Every other
// byte is preserved. It returns the number of values/sections that changed.
func patchAAPContent(data []byte, add1080 bool, tune Tune) ([]byte, int, map[string]string) {
	tune = normalizeTune(tune)
	text := string(data)
	lines := strings.SplitAfter(text, "\n")
	changed := 0
	seen := map[string]string{}
	section := ""
	have1080 := false
	genericHeader := -1
	genericInsertAt := -1
	eolStyle := "\n"
	if strings.Contains(text, "\r\n") {
		eolStyle = "\r\n"
	}
	for i, raw := range lines {
		if raw == "" {
			continue
		}
		line := raw
		eol := ""
		if strings.HasSuffix(line, "\r\n") {
			line = line[:len(line)-2]
			eol = "\r\n"
		} else if strings.HasSuffix(line, "\n") {
			line = line[:len(line)-1]
			eol = "\n"
		}
		if sm := sectionRe.FindStringSubmatch(line); sm != nil {
			section = strings.TrimSpace(sm[1])
			if section == "ScreenInfo1080" {
				have1080 = true
			}
			if section == "Generic" {
				genericHeader = i
				genericInsertAt = i + 1
			}
			continue
		}
		if section == "Generic" && strings.TrimSpace(line) != "" {
			genericInsertAt = i + 1
		}
		m := iniKeyRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key := m[2]
		want, ok := wantedAAPValue(section, key, tune)
		if !ok {
			continue
		}
		val := strings.TrimSpace(m[4])
		seen[section+"."+key] = val
		if val != want {
			lines[i] = m[1] + key + m[3] + want + eol
			changed++
		}
	}
	// enableAACSupport is absent from the stock [Generic] section; add it at the end of that
	// section when tuning is present, rather than creating a duplicate section.
	if genericHeader >= 0 && seen["Generic.enableAACSupport"] == "" {
		if _, exists := seen["Generic.enableAACSupport"]; !exists {
			want, _ := wantedAAPValue("Generic", "enableAACSupport", tune)
			if genericInsertAt < 0 || genericInsertAt > len(lines) {
				genericInsertAt = len(lines)
			}
			ins := "enableAACSupport=" + want + eolStyle
			lines = append(lines[:genericInsertAt], append([]string{ins}, lines[genericInsertAt:]...)...)
			changed++
			seen["Generic.enableAACSupport"] = ""
		}
	}
	out := strings.Join(lines, "")
	if add1080 && !have1080 {
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		out += "\n" + screenInfo1080Block(tune)
		changed++
		seen["ScreenInfo1080"] = "added"
	}
	return []byte(out), changed, seen
}

func huRemount(root *ShellConn, rw bool) bool {
	if rw {
		cmd := "mount -o remount,rw /dev/mmcblk0p2 / 2>/dev/null || mount -o remount,rw / 2>/dev/null; touch /.ntg6_wtest 2>/dev/null && { rm -f /.ntg6_wtest; echo WRITABLE_OK; } || echo WRITABLE_FAIL"
		out, _ := root.Exec(cmd, 15*time.Second)
		return strings.Contains(out, "WRITABLE_OK")
	}
	_, _ = root.Exec("sync; (mount -o remount,ro /dev/mmcblk0p2 / 2>/dev/null || mount -o remount,ro / 2>/dev/null); echo RO_DONE", 15*time.Second)
	return true
}

func (d *Daemon) backupOnce(root *ShellConn, src, bak string) error {
	if root.FileExists(bak) {
		return nil
	}
	tmp := bak + ".tmp"
	cmd := "mkdir -p " + sq(fsBackupDir) + " && rm -f " + sq(tmp) + " && cp -p " + sq(src) + " " + sq(tmp) + " && mv -f " + sq(tmp) + " " + sq(bak) + " && echo BACKUP_OK"
	out, err := root.Exec(cmd, 20*time.Second)
	if err != nil || !strings.Contains(out, "BACKUP_OK") {
		return fmt.Errorf("backup %s failed: %v %s", src, err, truncate(out, 120))
	}
	d.logf("Backed up %s -> %s", src, bak)
	return nil
}

// applyINI patches one runtime or template file. It returns the number of changed fields.
func (d *Daemon) applyINI(root *ShellConn, path, bak string, isTemplate bool) (int, error) {
	if !root.FileExists(path) {
		d.logf("Config not present (skipped): %s", path)
		return 0, nil
	}
	if err := d.backupOnce(root, path, bak); err != nil {
		return 0, err
	}
	orig, err := root.ReadFile(path, 2*1024*1024)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", path, err)
	}
	tune := d.getTune()
	patched, changed, seen := patchAAPContent(orig, true, tune)
	if changed == 0 {
		d.logf("%s already has fullscreen geometry", path)
		return 0, nil
	}
	if isTemplate && !huRemount(root, true) {
		return 0, fmt.Errorf("root filesystem is not writable for template %s", path)
	}
	_, err = root.PushFile("/tmp/ntg6_cfg.new", patched, "644", 25*time.Second)
	if err == nil {
		// cat > keeps the target inode, owner and mode; never use sed -i / mv for these.
		_, err = root.Exec("cat /tmp/ntg6_cfg.new > "+sq(path)+" && rm -f /tmp/ntg6_cfg.new && echo WRITE_OK", 15*time.Second)
	}
	if isTemplate {
		huRemount(root, false)
	}
	if err != nil {
		return 0, fmt.Errorf("write %s: %w", path, err)
	}
	keys := make([]string, 0, len(seen))
	for k, v := range seen {
		if k == "ScreenInfo1080" {
			keys = append(keys, k+"=added")
			continue
		}
		parts := strings.SplitN(k, ".", 2)
		if len(parts) == 2 {
			if want, ok := wantedAAPValue(parts[0], parts[1], tune); ok {
				if v == "" {
					v = "missing"
				}
				keys = append(keys, k+"="+v+"→"+want)
			}
		}
	}
	d.logf("Updated %s (%d fields: %s)", path, changed, strings.Join(keys, ", "))
	return changed, nil
}

func (d *Daemon) revertINIBackup(root *ShellConn, path, bak string, isTemplate bool) bool {
	if !root.FileExists(bak) {
		return false
	}
	if isTemplate && !huRemount(root, true) {
		d.logf("Cannot remount root writable to restore template %s", path)
		return false
	}
	out, err := root.Exec("[ -f "+sq(path)+" ] && cat "+sq(bak)+" > "+sq(path)+" && echo RESTORED || echo NO_TARGET", 15*time.Second)
	if isTemplate {
		huRemount(root, false)
	}
	ok := err == nil && strings.Contains(out, "RESTORED")
	if ok {
		d.logf("Restored %s from backup", path)
	}
	return ok
}

func (d *Daemon) restartRemoteUI(root *ShellConn, poll time.Duration) bool {
	// Everything runs in ONE Exec. On this EQC, systemctl restarting RemoteUI from inside our
	// transient root unit leaves subsequent separate Exec calls returning empty markers while
	// RemoteUI is actually running; a single scripted command (restart, poll with pidof, echo the
	// result) works reliably. reset-failed clears systemd's StartLimitBurst=4 counter, and
	// --no-block avoids waiting on the job. pidof is used instead of systemctl is-active.
	iters := int(poll / (2 * time.Second))
	if iters < 5 {
		iters = 5
	}
	cmd := fmt.Sprintf("systemctl reset-failed remoteui.service >/dev/null 2>&1 || true; "+
		"systemctl --no-block restart remoteui.service >/dev/null 2>&1 || true; "+
		"i=0; P=''; while [ $i -lt %d ]; do sleep 2; P=$(pidof RemoteUI 2>/dev/null); [ -n \"$P\" ] && break; i=$((i+1)); done; "+
		"echo SERVICE_PID=$P", iters)
	out, err := root.Exec(cmd, poll+25*time.Second)
	pid := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "SERVICE_PID=") {
			pid = strings.TrimSpace(strings.TrimPrefix(line, "SERVICE_PID="))
		}
	}
	if err == nil && pid != "" {
		d.logf("RemoteUI process is running (pid %s)", pid)
		return true
	}
	d.logf("RemoteUI did not start (pidof=%q err=%v output=%q)", pid, err, truncate(strings.TrimSpace(out), 300))
	return false
}

func (d *Daemon) copyXattrs(root *ShellConn, src, dst string) {
	cmd := "CAP=$(getfattr -n security.capability -e base64 " + sq(src) + " 2>/dev/null | sed -n 's/^security.capability=//p'); " +
		"[ -n \"$CAP\" ] && setfattr -n security.capability -v \"$CAP\" " + sq(dst) + " 2>/dev/null; " +
		"for a in security.SMACK64 security.SMACK64EXEC security.SMACK64MMAP; do v=$(getfattr -n \"$a\" " + sq(src) + " 2>/dev/null | sed -n \"s/^$a=//p\" | tr -d '\"'); [ -n \"$v\" ] && setfattr -n \"$a\" -v \"$v\" " + sq(dst) + " 2>/dev/null; done; echo XATTR_DONE"
	_, _ = root.Exec(cmd, 15*time.Second)
}

func (d *Daemon) doApply(mode string) {
	d.clearError()
	root := d.ensureRoot(8 * time.Second)
	if root == nil || root.Closed() {
		d.fail("No root channel. Start a car session first.")
		return
	}
	d.setStage("applying", "Inspecting the head unit before changing anything…")
	info, err := d.probeHU(false)
	if err != nil {
		d.fail("Inspection before apply failed: %v", err)
		return
	}
	d.mu.Lock()
	applied := d.st.Applied
	d.mu.Unlock()

	if info.BinaryState == "unsupported" {
		d.fail("This RemoteUI build does not contain the expected 720P resolution switch. Nothing was changed; the helper refused to patch blind.")
		return
	}
	if mode == "test" {
		if applied == "persist" {
			d.fail("The permanent patch is already installed. Test mode is not needed; use Revert first if you want to start over.")
			return
		}
		if applied == "test" {
			d.mu.Lock()
			d.st.Stage = "applied"
			d.st.Message = "Test patch is already active. Restore phone USB, plug in normally and check Android Auto."
			d.st.Next = "verify"
			d.mu.Unlock()
			return
		}
	}
	if mode == "persist" && applied == "persist" {
		d.mu.Lock()
		d.st.Stage = "applied"
		d.st.Message = "Permanent fullscreen patch is already installed. Restore phone USB and reconnect for Android Auto."
		d.st.Next = "done"
		d.mu.Unlock()
		return
	}

	// Normal persist-after-test flow: drop the bind overlay so the real stock file is visible.
	if mode == "persist" && info.Bind {
		d.logf("Removing test bind overlay before writing the permanent patch")
		_, _ = root.Exec("umount "+sq(remoteUIPath)+" 2>/dev/null || umount -l "+sq(remoteUIPath)+" 2>/dev/null; sync; grep -i 'remoteui/bin/RemoteUI' /proc/mounts || true", 15*time.Second)
		// The inspection above went through the bind mount and therefore saw the PATCHED copy
		// (BinaryState=patched, stock hash = patched hash). Re-inspect the real on-disk file now
		// that the overlay is gone; otherwise the stock-hash check below misfires and thinks the
		// stock binary is "already patched".
		refreshed, rerr := d.probeHU(false)
		if rerr != nil {
			d.fail("Inspection after removing test mount failed: %v", rerr)
			return
		}
		info = refreshed
	}

	// Re-check the on-disk binary against the known stock hash before any write.
	stock := info.StockMD5
	if stock == "" {
		stock = info.RemoteUIMD5
	}
	diskMD5, err := root.MD5(remoteUIPath)
	if err != nil {
		d.fail("Cannot read RemoteUI on the head unit: %v", err)
		return
	}
	if diskMD5 != stock {
		// Already-patched on disk can be normal if scan says PATCHED; report clearly instead of stacking patches.
		if info.BinaryState == "patched" && !info.Bind {
			d.mu.Lock()
			d.st.Applied = "persist"
			d.st.CanRevert = info.OrigBackup
			d.st.Stage = "applied"
			d.st.Message = "RemoteUI on disk is already patched. Restoring phone USB is safe."
			d.st.Next = "done"
			d.mu.Unlock()
			d.probeHU(false)
			return
		}
		d.fail("On-disk RemoteUI (%s) does not match the stock/backup hash (%s). Nothing was written; run Revert or inspect first.", diskMD5, stock)
		return
	}

	// 1) Patch a copy in /tmp. Original on-disk file is untouched so far.
	d.setStage("applying", "Patching a temporary RemoteUI copy (stock file still untouched)…")
	out, err := root.Exec(helperPath+" patch "+sq(remoteUIPath)+" /tmp/RemoteUI.patched 2>&1", 45*time.Second)
	hs := parseHelperScan(out)
	if err != nil || !hs.ok || !(hs.state == "stock" || hs.state == "mixed") || !strings.Contains(out, "RESULT=PATCHED") {
		d.fail("RemoteUI helper did not produce a patched copy: %s", truncate(strings.TrimSpace(out), 240))
		return
	}
	d.logf("Temporary RemoteUI copy patched: %d resolution profile(s), %d pairs", hs.pairs, hs.pairs)

	if mode == "test" {
		d.applyTest(root, hs)
		return
	}
	d.applyPersist(root, stock, hs)
}

func (d *Daemon) applyTest(root *ShellConn, hs helperScan) {
	// 2) Bind-mount the patched /tmp copy over the stock binary, replicating file caps + SMACK.
	d.setStage("applying", "Mounting the test copy over RemoteUI (non-persistent)…")
	const testCopy = "/tmp/RemoteUI.test"
	cmd := "cp -p /tmp/RemoteUI.patched " + testCopy + " 2>/dev/null || cp /tmp/RemoteUI.patched " + testCopy + "; " +
		"CAP=$(getfattr -n security.capability -e base64 " + remoteUIPath + " 2>/dev/null | sed -n 's/^security.capability=//p'); " +
		"[ -n \"$CAP\" ] && setfattr -n security.capability -v \"$CAP\" " + testCopy + " 2>/dev/null; " +
		"for a in security.SMACK64 security.SMACK64EXEC security.SMACK64MMAP; do v=$(getfattr -n \"$a\" " + remoteUIPath + " 2>/dev/null | sed -n \"s/^$a=//p\" | tr -d '\"'); [ -n \"$v\" ] && setfattr -n \"$a\" -v \"$v\" " + testCopy + " 2>/dev/null; done; " +
		"mount --bind " + testCopy + " " + remoteUIPath + " && echo BIND_OK || echo BIND_FAIL"
	out, err := root.Exec(cmd, 20*time.Second)
	if err != nil || !strings.Contains(out, "BIND_OK") {
		d.fail("Could not bind-mount the test copy over RemoteUI (%s). Nothing persistent was changed.", truncate(strings.TrimSpace(out), 160))
		return
	}
	d.logf("Test bind mount active (on-disk RemoteUI still stock)")

	// 3) Runtime Android Auto geometry (writable /var).
	d.setStage("applying", "Writing fullscreen Android Auto geometry to the runtime config…")
	if _, err := d.applyINI(root, aapINIPath, aapBak, false); err != nil {
		d.fail("Runtime INI update failed: %v — rolling back test mount", err)
		d.rollbackTest(root)
		return
	}
	if _, err := d.applyINI(root, aap39Path, aap39Bak, false); err != nil {
		d.fail("Runtime INI update failed: %v — rolling back test mount", err)
		d.rollbackTest(root)
		return
	}

	d.setStage("applying", "Restarting RemoteUI and waiting for it to come up…")
	if !d.restartRemoteUI(root, 70*time.Second) {
		d.fail("RemoteUI did not stay active with the test patch — rolling back automatically.")
		d.rollbackTest(root)
		return
	}
	d.finishApply(root, "test")
}

func (d *Daemon) rollbackTest(root *ShellConn) {
	_, _ = root.Exec("umount "+sq(remoteUIPath)+" 2>/dev/null || umount -l "+sq(remoteUIPath)+" 2>/dev/null; echo UNMOUNTED", 15*time.Second)
	d.revertINIBackup(root, aapINIPath, aapBak, false)
	d.revertINIBackup(root, aap39Path, aap39Bak, false)
	_ = d.restartRemoteUI(root, 60*time.Second)
	if info, err := d.probeHU(false); err == nil {
		d.logf("Rollback state: bind=%v binary=%s applied=%s", info.Bind, info.BinaryState, d.st.Applied)
	}
}

func (d *Daemon) applyPersist(root *ShellConn, stock string, hs helperScan) {
	// 2) Save an off-write-window backup of the stock on-disk binary.
	if err := d.backupOnce(root, remoteUIPath, origBackup); err != nil {
		d.fail("%v — nothing written", err)
		return
	}
	origMD5, err := root.MD5(origBackup)
	if err != nil || origMD5 != stock {
		d.fail("Stock backup verification failed (want %s, got %s). Nothing written.", stock, origMD5)
		return
	}

	// 3) Write patched binary atomically inside one short rw window.
	d.setStage("applying", "Writing the permanent RemoteUI patch (short read-write window)…")
	if !huRemount(root, true) {
		d.fail("Root filesystem could not be remounted read-write. Nothing written.")
		return
	}
	cmd := "cp -p /tmp/RemoteUI.patched " + remoteUIPath + ".new && " +
		"CAP=$(getfattr -n security.capability -e base64 " + remoteUIPath + " 2>/dev/null | sed -n 's/^security.capability=//p'); " +
		"[ -n \"$CAP\" ] && setfattr -n security.capability -v \"$CAP\" " + remoteUIPath + ".new 2>/dev/null; " +
		"for a in security.SMACK64 security.SMACK64EXEC security.SMACK64MMAP; do v=$(getfattr -n \"$a\" " + remoteUIPath + " 2>/dev/null | sed -n \"s/^$a=//p\" | tr -d '\"'); [ -n \"$v\" ] && setfattr -n \"$a\" -v \"$v\" " + remoteUIPath + ".new 2>/dev/null; done; " +
		"mv -f " + remoteUIPath + ".new " + remoteUIPath + " && sync && echo SWAP_DONE"
	out, err := root.Exec(cmd, 25*time.Second)
	huRemount(root, false)
	if err != nil || !strings.Contains(out, "SWAP_DONE") {
		_, _ = root.Exec("rm -f "+remoteUIPath+".new", 10*time.Second)
		d.fail("Atomic swap of RemoteUI failed: %s", truncate(strings.TrimSpace(out), 200))
		return
	}
	newMD5, _ := root.MD5(remoteUIPath)
	d.logf("RemoteUI on disk updated (md5 %s → %s), root remounted read-only", stock, newMD5)

	// 4) Runtime Android Auto geometry.
	d.setStage("applying", "Writing fullscreen Android Auto geometry to the runtime config…")
	if _, err := d.applyINI(root, aapINIPath, aapBak, false); err != nil {
		d.fail("Runtime INI update failed: %v — restoring stock RemoteUI and config", err)
		d.rollbackPersist(root, stock)
		d.revertAllINIs(root)
		return
	}
	if _, err := d.applyINI(root, aap39Path, aap39Bak, false); err != nil {
		d.fail("Runtime INI update failed: %v — restoring stock RemoteUI and config", err)
		d.rollbackPersist(root, stock)
		d.revertAllINIs(root)
		return
	}
	// 5) Master template: only density / aspect / known width keys, so a config regeneration
	// does not silently undo the geometry. Backed up and reversible.
	d.setStage("applying", "Updating the read-only Android Auto template…")
	if _, err := d.applyINI(root, optAapPath, optAapBak, true); err != nil {
		d.logf("Template update skipped/failed: %v (runtime config is still applied)", err)
	}

	// 6) Restart + health gate; roll back automatically if RemoteUI will not stay active.
	d.setStage("applying", "Restarting RemoteUI and verifying it stays active…")
	if !d.restartRemoteUI(root, 75*time.Second) {
		d.fail("RemoteUI did not stay active after the permanent patch — rolling back to stock.")
		d.rollbackPersist(root, stock)
		d.revertAllINIs(root)
		_ = d.restartRemoteUI(root, 60*time.Second)
		return
	}
	d.finishApply(root, "persist")
}

func (d *Daemon) revertAllINIs(root *ShellConn) {
	d.revertINIBackup(root, aapINIPath, aapBak, false)
	d.revertINIBackup(root, aap39Path, aap39Bak, false)
	d.revertINIBackup(root, optAapPath, optAapBak, true)
}

func (d *Daemon) rollbackPersist(root *ShellConn, stock string) {
	origMD5, _ := root.MD5(origBackup)
	if origMD5 != stock {
		d.logf("AUTO-ROLLBACK FAILED: backup hash %s does not match stock %s", origMD5, stock)
		return
	}
	if !huRemount(root, true) {
		d.logf("AUTO-ROLLBACK FAILED: root not writable")
		return
	}
	out, _ := root.Exec("cat "+sq(origBackup)+" > "+sq(remoteUIPath)+" && sync && echo RESTORE_DONE", 30*time.Second)
	huRemount(root, false)
	if strings.Contains(out, "RESTORE_DONE") {
		d.logf("Restored stock RemoteUI from on-HU backup (md5 %s)", stock)
	}
}

func (d *Daemon) finishApply(root *ShellConn, mode string) {
	if info, err := d.probeHU(false); err == nil {
		d.mu.Lock()
		d.st.HU = info
		d.st.Applied = mode
		d.st.CanRevert = true
		d.st.Stage = "applied"
		d.st.Error = ""
		d.st.Next = "verify"
		if mode == "test" {
			d.st.Message = "Test patch is active. Restore phone USB, plug in normally and check that Android Auto fills the display and touches land correctly."
		} else {
			d.st.Message = "Permanent fullscreen patch installed. Restore phone USB and reconnect for Android Auto."
			d.st.Next = "done"
		}
		d.st.UpdatedAt = time.Now().Unix()
		d.mu.Unlock()
	}
	d.logf("APPLY %s finished successfully", mode)
}

// doTune applies the current Tune settings to the head-unit INI files and restarts RemoteUI.
// If there is no live session it only records the settings for the next apply. On failure it
// restores the previous Tune and re-writes the INIs before restarting RemoteUI again.
func (d *Daemon) doTune() {
	d.clearError()
	newTune := d.getTune()
	prevTune := d.takeTuneRollback()
	root := d.ensureRoot(8 * time.Second)
	if root == nil {
		d.logf("Tuning saved (touch=%s, aac=%v, density=%s); no live car session to apply it",
			newTune.TouchMode, newTune.AAC, newTune.Density)
		d.setStage("idle", "Tuning saved. Start a car session and it will be applied.")
		return
	}
	applied := d.snapshot().Applied
	d.setStage("tuning", "Applying tuning changes…")
	d.logf("Applying tuning: touch=%s, aac=%v, density=%s", newTune.TouchMode, newTune.AAC, newTune.Density)

	writeAll := func() error {
		if _, err := d.applyINI(root, aapINIPath, aapBak, false); err != nil {
			return err
		}
		if _, err := d.applyINI(root, aap39Path, aap39Bak, false); err != nil {
			return err
		}
		if _, err := d.applyINI(root, optAapPath, optAapBak, true); err != nil {
			d.logf("Template update skipped/failed: %v (runtime config is still applied)", err)
		}
		return nil
	}
	if err := writeAll(); err != nil {
		d.restoreTune(prevTune, root)
		d.fail("Tuning apply failed: %v — previous settings restored", err)
		return
	}
	if !d.restartRemoteUI(root, 75*time.Second) {
		d.restoreTune(prevTune, root)
		d.fail("RemoteUI did not stay active with the tuning change — previous settings restored")
		return
	}
	if info, err := d.probeHU(false); err == nil {
		d.mu.Lock()
		d.st.HU = info
		d.mu.Unlock()
	}
	d.mu.Lock()
	if applied == "persist" {
		d.st.Applied = "persist"
		d.st.CanRevert = true
		d.st.Stage = "applied"
		d.st.Error = ""
		d.st.Next = "done"
		d.st.Message = "Tuning applied. Permanent fullscreen patch still installed; restore phone USB when ready."
	} else if applied == "test" {
		d.st.Applied = "test"
		d.st.CanRevert = true
		d.st.Stage = "applied"
		d.st.Error = ""
		d.st.Next = "verify"
		d.st.Message = "Tuning applied to the test patch. Restore phone USB and check Android Auto."
	} else {
		d.st.Stage = "ready"
		d.st.Error = ""
		d.st.Next = "apply"
		d.st.Message = "Tuning applied. Restore phone USB or continue with fullscreen setup."
	}
	d.st.UpdatedAt = time.Now().Unix()
	d.mu.Unlock()
	d.logf("Tuning applied successfully")
}

func (d *Daemon) restoreTune(prev Tune, root *ShellConn) {
	prev = normalizeTune(prev)
	_ = saveTune(prev)
	d.setTune(prev)
	if root == nil || root.Closed() {
		return
	}
	d.logf("Rolling tuning back to touch=%s, aac=%v, density=%s", prev.TouchMode, prev.AAC, prev.Density)
	_, _ = d.applyINI(root, aapINIPath, aapBak, false)
	_, _ = d.applyINI(root, aap39Path, aap39Bak, false)
	_, _ = d.applyINI(root, optAapPath, optAapBak, true)
	_ = d.restartRemoteUI(root, 60*time.Second)
}

func (d *Daemon) doRevert() {
	d.clearError()
	root := d.ensureRoot(8 * time.Second)
	if root == nil || root.Closed() {
		d.fail("No root channel. Start a car session first, then revert.")
		return
	}
	d.setStage("reverting", "Restoring stock RemoteUI and Android Auto config…")
	info, err := d.probeHU(false)
	if err != nil {
		d.fail("Inspection before revert failed: %v", err)
		return
	}
	// 1) Drop any test bind mount.
	if info.Bind {
		_, _ = root.Exec("umount "+sq(remoteUIPath)+" 2>/dev/null || umount -l "+sq(remoteUIPath)+" 2>/dev/null; sync; echo UNMOUNTED", 15*time.Second)
		d.logf("Removed test bind mount")
		if refreshed, rerr := d.probeHU(false); rerr == nil {
			info = refreshed
		}
	}
	// 2) Restore on-disk RemoteUI if it differs from the stock backup or still scans as patched.
	stock := info.StockMD5
	diskMD5, _ := root.MD5(remoteUIPath)
	needsBinaryRestore := (diskMD5 != "" && stock != "" && diskMD5 != stock) || info.BinaryState == "patched" || info.BinaryState == "mixed"
	if needsBinaryRestore {
		if info.OrigBackup {
			if huRemount(root, true) {
				tmp := remoteUIPath + ".new"
				// Never redirect 'cat > RemoteUI': the running executable gives ETXTBSY ("Text file
				// busy"). Copy the backup to a temp file, mirror the live file's xattrs, then
				// atomically rename it over RemoteUI (same method as the permanent patch).
				_, _ = root.Exec("rm -f "+sq(tmp), 10*time.Second)
				copyOut, _ := root.Exec("cp -p "+sq(origBackup)+" "+sq(tmp)+" && echo COPY_OK || echo COPY_FAIL", 25*time.Second)
				if strings.Contains(copyOut, "COPY_OK") {
					d.copyXattrs(root, remoteUIPath, tmp)
					out, _ := root.Exec("mv -f "+sq(tmp)+" "+sq(remoteUIPath)+" && sync && echo RESTORE_DONE", 25*time.Second)
					if strings.Contains(out, "RESTORE_DONE") {
						got, _ := root.MD5(remoteUIPath)
						if stock != "" && got != stock {
							d.logf("Warning: restored RemoteUI md5 %s differs from expected stock %s", got, stock)
						} else {
							d.logf("Restored stock RemoteUI from backup (md5 %s)", stock)
						}
					} else {
						_, _ = root.Exec("rm -f "+sq(tmp), 10*time.Second)
						d.logf("Warning: RemoteUI restore swap did not confirm")
					}
				} else {
					d.logf("Warning: could not copy RemoteUI backup to temporary file")
				}
				huRemount(root, false)
			} else {
				d.logf("Warning: root filesystem would not remount read-write; RemoteUI not restored")
			}
		} else {
			d.logf("Warning: RemoteUI differs from stock but no stock backup exists on the head unit")
		}
	} else {
		d.logf("On-disk RemoteUI is already stock")
	}
	// 3) Restore INI files from our backups.
	d.revertAllINIs(root)

	d.setStage("reverting", "Restarting RemoteUI…")
	if !d.restartRemoteUI(root, 75*time.Second) {
		d.fail("RemoteUI did not become active after revert. Do not power-cycle the head unit; reconnect and retry Revert.")
		return
	}
	if info2, err := d.probeHU(false); err == nil {
		d.mu.Lock()
		d.st.HU = info2
		d.st.Applied = "none"
		d.st.CanRevert = info2.Bind || info2.OrigBackup && info2.RemoteUIMD5 != info2.StockMD5
		d.st.Stage = "ready"
		d.st.Error = ""
		d.st.Next = "apply"
		d.st.Message = "Stock state restored. Restore phone USB and reconnect normally."
		d.st.UpdatedAt = time.Now().Unix()
		d.mu.Unlock()
	}
	d.logf("REVERT finished")
}

var _ = errors.Is
var _ = os.ErrNotExist
