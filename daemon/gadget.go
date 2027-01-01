package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	huIP              = "192.168.42.1"
	piIP              = "192.168.42.50"
	gcfPort           = 2021
	rootPort          = 4004
	gadgetName        = "ntg6"
	configfsRoot      = "/config/usb_gadget"
	origUsbConfigFile = "/data/local/tmp/ntg6d.usbconfig"
	// An unknown sys.usb.config value: Android init has no action for it, so it neither binds
	// stock g1 nor stops adbd. That lets us take the UDC while Wi-Fi ADB stays alive.
	sessionUsbConfig = "ntg6_gadget"
)

func shellPath() string {
	if _, err := os.Stat("/system/bin/sh"); err == nil {
		return "/system/bin/sh"
	}
	return "/bin/sh"
}

func shellEnv() []string {
	env := os.Environ()
	path := "PATH=/system/bin:/system/xbin:/vendor/bin:/sbin:/bin:/usr/bin:/usr/sbin:/usr/local/bin"
	replaced := false
	for i, e := range env {
		if strings.HasPrefix(e, "PATH=") {
			env[i] = path
			replaced = true
		}
	}
	if !replaced {
		env = append(env, path)
	}
	return env
}

func runShellTimeout(cmd string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, shellPath(), "-c", cmd)
	c.Env = shellEnv()
	b, err := c.CombinedOutput()
	return string(b), err
}

func runShell(cmd string) (string, error) {
	return runShellTimeout(cmd, 8*time.Second)
}

func getProp(name string) string {
	out, _ := runShellTimeout("getprop "+name, 4*time.Second)
	return strings.TrimSpace(out)
}

func (d *Daemon) enterPermissive() {
	enforce := readTrim("/sys/fs/selinux/enforce")
	d.mu.Lock()
	if d.origSEL == "" {
		d.origSEL = enforce
	}
	d.mu.Unlock()
	if enforce == "1" {
		if err := os.WriteFile("/sys/fs/selinux/enforce", []byte("0"), 0644); err != nil {
			d.logf("Warning: cannot set SELinux permissive: %v", err)
		} else {
			d.logf("SELinux set permissive for the helper session")
		}
	}
}

func (d *Daemon) restoreSelinux() {
	d.mu.Lock()
	orig := d.origSEL
	d.origSEL = ""
	d.mu.Unlock()
	if orig == "1" {
		_ = os.WriteFile("/sys/fs/selinux/enforce", []byte("1"), 0644)
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func writeConfig(path, value string) error {
	return os.WriteFile(path, []byte(value+"\n"), 0644)
}

func unbindGadget(name string) bool {
	p := filepath.Join(configfsRoot, name, "UDC")
	if !fileExists(p) {
		return true
	}
	for attempt := 0; attempt < 8; attempt++ {
		if readTrim(p) == "" {
			return true
		}
		_ = os.WriteFile(p, []byte("\n"), 0644)
		for i := 0; i < 10; i++ {
			if readTrim(p) == "" {
				return true
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return readTrim(p) == ""
}

func cleanupGadget(name string) {
	base := filepath.Join(configfsRoot, name)
	if !fileExists(base) {
		return
	}
	unbindGadget(name)
	// configfs requires removing entries in reverse order.
	_ = os.Remove(filepath.Join(base, "configs", "c.1", "ncm.usb0"))
	_ = os.Remove(filepath.Join(base, "configs", "c.1", "strings", "0x409", "configuration"))
	_ = os.Remove(filepath.Join(base, "configs", "c.1", "strings", "0x409"))
	_ = os.Remove(filepath.Join(base, "configs", "c.1", "strings"))
	_ = os.Remove(filepath.Join(base, "configs", "c.1"))
	_ = os.Remove(filepath.Join(base, "configs"))
	_ = os.Remove(filepath.Join(base, "functions", "ncm.usb0"))
	_ = os.Remove(filepath.Join(base, "functions"))
	_ = os.Remove(filepath.Join(base, "strings", "0x409", "serialnumber"))
	_ = os.Remove(filepath.Join(base, "strings", "0x409", "product"))
	_ = os.Remove(filepath.Join(base, "strings", "0x409", "manufacturer"))
	_ = os.Remove(filepath.Join(base, "strings", "0x409"))
	_ = os.Remove(filepath.Join(base, "strings"))
	_ = os.Remove(base)
}

func g1Owner() string {
	entries, err := os.ReadDir(configfsRoot)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if readTrim(filepath.Join(configfsRoot, e.Name(), "UDC")) != "" {
			return e.Name()
		}
	}
	return ""
}

func firstUDC() string {
	entries, err := os.ReadDir("/sys/class/udc")
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.Name() != "" {
			return e.Name()
		}
	}
	return ""
}

func randomMAC() string {
	// Locally administered, unicast.
	b := make([]byte, 6)
	now := time.Now().UnixNano()
	b[0] = 0x02 | byte((now>>8)&0xfc)
	b[1] = byte(now)
	for i := 2; i < 6; i++ {
		b[i] = byte((now >> (uint(i) * 5)) ^ int64(i*73+11))
	}
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
}

func (d *Daemon) stopUsbServicesLocked() {
	// Find running USB HAL / usbd init services from getprop, so we do not hardcode a
	// LineageOS-version-specific HAL suffix.
	out, _ := runShell("getprop")
	var names []string
	for _, line := range strings.Split(out, "\n") {
		// [init.svc.vendor.usb-hal-1-3]: [running]
		if !strings.HasPrefix(line, "[init.svc.") || !strings.HasSuffix(strings.TrimSpace(line), "[running]") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(line[:strings.Index(line, "]:")], "[init.svc."), " ")
		if name == "usbd" || strings.Contains(name, "usb-hal") || strings.Contains(name, "usb_hal") {
			names = append(names, name)
		}
	}
	if !contains(names, "usbd") {
		if strings.Contains(out, "[init.svc.usbd]:") {
			names = append(names, "usbd")
		}
	}
	d.mu.Lock()
	d.stoppedServices = names
	d.mu.Unlock()
	d.logf("Stopping USB init services: %v", names)
	for _, n := range names {
		_, _ = runShell("setprop ctl.stop " + n)
	}
	// Wait until they actually report stopped, so nothing can re-bind stock g1 behind us.
	for i := 0; i < 30 && len(names) > 0; i++ {
		outNow, _ := runShell("getprop")
		still := false
		for _, n := range names {
			if strings.Contains(outNow, "[init.svc."+n+"]: [running]") {
				still = true
				break
			}
		}
		if !still {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func contains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

func (d *Daemon) prepareGadget() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("helper is not root (uid %d)", os.Geteuid())
	}
	if !fileExists(configfsRoot) {
		return fmt.Errorf("this kernel has no USB configfs at %s", configfsRoot)
	}
	udc := firstUDC()
	if udc == "" {
		return fmt.Errorf("no USB device controller (UDC) found — is the phone connected in charging-only mode?")
	}
	if !fileExists("/config/usb_gadget/g1") {
		d.logf("Note: stock gadget g1 not present; a custom NCM gadget will still be created")
	}

	// SELinux permissive is required to write configfs/network state from this process. It is
	// normally already set by main() for the helper lifetime; re-check in case it was changed.
	enforce := readTrim("/sys/fs/selinux/enforce")
	if enforce == "1" {
		d.enterPermissive()
	}

	// Point sys.usb.config at an UNKNOWN value before touching the UDC. Init's actions only
	// match known values (adb, mtp,adb, none, ...), so no init action runs: g1 is not re-bound
	// and adbd is NOT stopped (Wi-Fi ADB stays reachable throughout the session).
	origUsbConfig := getProp("sys.usb.config")
	if origUsbConfig == sessionUsbConfig || origUsbConfig == "none" || origUsbConfig == "" {
		if b, err := os.ReadFile(origUsbConfigFile); err == nil {
			origUsbConfig = strings.TrimSpace(string(b))
		}
	}
	if origUsbConfig == "" || origUsbConfig == sessionUsbConfig || origUsbConfig == "none" {
		origUsbConfig = "mtp,adb"
	}
	_ = os.WriteFile(origUsbConfigFile, []byte(origUsbConfig+"\n"), 0644)
	d.mu.Lock()
	d.origUsbConfig = origUsbConfig
	// From this point on the session owns the USB stack, even if a later step fails: the
	// auto-restore path keys off these flags to put sys.usb.config and USB services back.
	d.st.Session = true
	d.st.GadgetUp = true
	d.mu.Unlock()
	d.logf("Temporarily parking sys.usb.config (was %q) so the controller is free without stopping adbd", origUsbConfig)
	_, _ = runShell("setprop sys.usb.config " + sessionUsbConfig)
	time.Sleep(250 * time.Millisecond)

	// Stopping usbd/HAL will not re-bind g1 because sys.usb.config no longer matches any action.
	d.logf("Stopping Android USB services so they do not fight the custom gadget")
	d.stopUsbServicesLocked()
	time.Sleep(250 * time.Millisecond)

	// Unbind the stock Android gadget and any previous copy of ours.
	if !unbindGadget("g1") {
		return fmt.Errorf("could not unbind stock USB gadget g1 (still bound to %s); nothing was changed", readTrim(filepath.Join(configfsRoot, "g1", "UDC")))
	}
	if !unbindGadget("gncm") {
		d.logf("Warning: existing gncm gadget did not release its UDC")
	}
	cleanupGadget(gadgetName)
	time.Sleep(200 * time.Millisecond)
	if owner := g1Owner(); owner != "" && owner != gadgetName {
		return fmt.Errorf("USB controller is still owned by gadget %q; nothing was changed", owner)
	}

	base := filepath.Join(configfsRoot, gadgetName)
	dirs := []string{
		base, base + "/strings/0x409", base + "/configs/c.1/strings/0x409",
		base + "/functions/ncm.usb0",
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %v", dir, err)
		}
	}
	attrs := map[string]string{
		base + "/idVendor":                                "0x25e1", // same IDs as the Raspberry Pi toolkit gadget
		base + "/idProduct":                               "0x4d00",
		base + "/bcdUSB":                                  "0x0100",
		base + "/bcdDevice":                               "0x0101",
		base + "/bDeviceClass":                            "0x00",
		base + "/bDeviceSubClass":                         "0x00",
		base + "/bDeviceProtocol":                         "0x00",
		base + "/bMaxPacketSize0":                         "0x40",
		base + "/strings/0x409/manufacturer":              "Raspberry Pi",
		base + "/strings/0x409/product":                   "USB Ethernet",
		base + "/strings/0x409/serialnumber":              "0001",
		base + "/configs/c.1/strings/0x409/configuration": "CDC NCM",
		base + "/configs/c.1/MaxPower":                    "250",
		base + "/configs/c.1/bmAttributes":                "0x80",
		// Do not write any ncm.usb0 function attributes: on the 5T kernel they are only accessible
		// after the function is bound (ENODEV before that), and naming the function ncm.usb0 already
		// gives the net device the name "usb0". The kernel generates the MAC addresses.
	}
	for path, val := range attrs {
		if err := writeConfig(path, val); err != nil {
			cleanupGadget(gadgetName)
			return fmt.Errorf("write %s: %v", path, err)
		}
	}
	// configfs resolves the symlink target itself, so use an absolute path inside this gadget.
	if err := os.Symlink(base+"/functions/ncm.usb0", base+"/configs/c.1/ncm.usb0"); err != nil {
		cleanupGadget(gadgetName)
		return fmt.Errorf("link NCM function: %v", err)
	}
	if err := writeConfig(base+"/UDC", udc); err != nil {
		cleanupGadget(gadgetName)
		return fmt.Errorf("bind gadget to %s: %v", udc, err)
	}

	// Wait for the network interface created by ncm.usb0.
	ok := false
	for i := 0; i < 50; i++ {
		if fileExists("/sys/class/net/usb0") {
			ok = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ok {
		cleanupGadget(gadgetName)
		return fmt.Errorf("NCM gadget bound, but usb0 did not appear (kernel NCM function missing?)")
	}

	// Android's ConnectivityService adopts a new usb0 as an Ethernet network and can flush a
	// manually added IPv4 address a few seconds after the interface appears. Configure once,
	// confirm, then keep a small keeper running for the session that re-adds the address if
	// Android ever clears it.
	if err := d.configureUSBAddress(); err != nil {
		return err
	}
	go d.keepUSBAddress()

	d.mu.Lock()
	d.st.Session = true
	d.st.GadgetUp = true
	d.st.Link = false
	d.st.Root = false
	d.st.HU.Connected = false
	d.mu.Unlock()
	d.logf("USB NCM gadget is up on %s (%s) — phone is %s", udc, readTrim("/sys/class/net/usb0/address"), piIP)
	return nil
}

func (d *Daemon) usbAddressPresent() bool {
	out, _ := runShellTimeout("ip -4 addr show dev usb0 2>/dev/null", 3*time.Second)
	return strings.Contains(out, piIP)
}

func (d *Daemon) configureUSBAddress() error {
	cmd := "ip link set usb0 up; ip addr flush dev usb0 scope global 2>/dev/null; ip addr add " + piIP + "/24 dev usb0; ip link set usb0 up; ip route replace " + huIP + "/32 dev usb0"
	out, err := runShellTimeout(cmd, 6*time.Second)
	if err != nil {
		d.logf("Network setup output: %s", strings.TrimSpace(out))
		return fmt.Errorf("could not configure usb0: %v", err)
	}
	time.Sleep(400 * time.Millisecond)
	if !d.usbAddressPresent() {
		out, _ := runShellTimeout("ip link set usb0 up; ip addr add "+piIP+"/24 dev usb0 2>&1; ip -4 addr show dev usb0", 4*time.Second)
		d.logf("usb0 address retry: %s", truncate(strings.TrimSpace(out), 220))
		if !strings.Contains(out, piIP) {
			return fmt.Errorf("usb0 did not take address %s", piIP)
		}
	}
	return nil
}

// keepUSBAddress re-adds 192.168.42.50 if Android's network stack flushes it while the session
// is active. It exits as soon as our gadget is unbound or a different gadget owns the UDC.
func (d *Daemon) keepUSBAddress() {
	reAdded := 0
	for {
		time.Sleep(900 * time.Millisecond)
		if readTrim(filepath.Join(configfsRoot, gadgetName, "UDC")) == "" {
			return
		}
		if !fileExists("/sys/class/net/usb0") || d.usbAddressPresent() {
			continue
		}
		if reAdded >= 12 {
			// Keep checking less often after the initial ConnectivityService settle window.
			time.Sleep(4 * time.Second)
		}
		if readTrim(filepath.Join(configfsRoot, gadgetName, "UDC")) == "" {
			return
		}
		if !d.usbAddressPresent() {
			_, _ = runShellTimeout("ip link set usb0 up; ip addr add "+piIP+"/24 dev usb0 2>/dev/null; ip route replace "+huIP+"/32 dev usb0 2>/dev/null", 4*time.Second)
			if reAdded == 0 {
				d.logf("Re-added %s/24 on usb0 after Android's network stack cleared it", piIP)
			}
			reAdded++
		}
	}
}

// udcBusy reports whether any gadget other than except is currently bound to a UDC.
func udcBusy(except string) bool {
	entries, err := os.ReadDir(configfsRoot)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() == except {
			continue
		}
		if readTrim(filepath.Join(configfsRoot, e.Name(), "UDC")) != "" {
			return true
		}
	}
	return false
}

func (d *Daemon) restoreUSB(verbose bool) {
	onConfigfs := fileExists(configfsRoot)
	d.mu.Lock()
	weTouchedUSB := d.st.Session || d.st.GadgetUp
	d.mu.Unlock()
	ourGadget := readTrim(filepath.Join(configfsRoot, gadgetName, "UDC")) != ""
	// If this daemon never started a session and our gadget is not bound, leave the user's
	// existing USB gadget (for example their old gncm Mac link) completely alone.
	if onConfigfs && (weTouchedUSB || ourGadget) {
		d.restoreUSBGadget(verbose)
	} else if verbose && weTouchedUSB {
		d.logf("Phone USB restored (no gadget changes were needed).")
	}
	d.mu.Lock()
	d.stoppedServices = nil
	d.st.Session = false
	d.st.Root = false
	d.st.Link = false
	d.st.GadgetUp = false
	d.st.Stage = "idle"
	d.st.Error = ""
	d.st.Message = "Phone USB is back in Android mode. Unplug the phone, connect it normally and open Android Auto."
	d.st.Next = "start"
	d.st.UpdatedAt = time.Now().Unix()
	d.mu.Unlock()
	if verbose {
		d.logf("Phone USB restored.")
	}
}

func (d *Daemon) restoreUSBGadget(verbose bool) {
	// Unbind and remove only our gadget; leave the user's pre-existing gncm untouched.
	if fileExists(filepath.Join(configfsRoot, gadgetName)) {
		cleanupGadget(gadgetName)
	}
	udc := firstUDC()
	g1 := filepath.Join(configfsRoot, "g1")
	d.mu.Lock()
	origUsb := d.origUsbConfig
	svcs := append([]string(nil), d.stoppedServices...)
	d.mu.Unlock()
	if origUsb == "" || origUsb == sessionUsbConfig || origUsb == "none" {
		if b, err := os.ReadFile(origUsbConfigFile); err == nil {
			origUsb = strings.TrimSpace(string(b))
		}
	}
	if origUsb == "" || origUsb == sessionUsbConfig || origUsb == "none" {
		origUsb = "mtp,adb"
	}
	_ = os.Remove(origUsbConfigFile)

	// Re-apply Android's original USB config. This makes init link and bind stock g1 and start
	// the normal USB stack, instead of racing us to it.
	if udc != "" && fileExists(g1) && !udcBusy("g1") {
		_, _ = runShell("setprop sys.usb.config " + origUsb)
		if verbose {
			d.logf("Restored sys.usb.config=%s", origUsb)
		}
		time.Sleep(650 * time.Millisecond)
	}

	// Start only the services this session stopped, in reverse order (HAL first, then usbd).
	for i := len(svcs) - 1; i >= 0; i-- {
		_, _ = runShell("setprop ctl.start " + svcs[i])
	}
	if len(svcs) > 0 {
		time.Sleep(450 * time.Millisecond)
	}
	// Ensure adbd is running if the restored config includes ADB (init normally starts it).
	if strings.Contains(origUsb, "adb") {
		_, _ = runShell("setprop ctl.start adbd")
	}
	// Re-apply once more after the HAL is up; then fall back to a direct bind if needed.
	if udc != "" && fileExists(g1) && readTrim(g1+"/UDC") == "" && !udcBusy("g1") {
		_, _ = runShell("setprop sys.usb.config " + origUsb)
		time.Sleep(500 * time.Millisecond)
	}
	if udc != "" && fileExists(g1) && readTrim(g1+"/UDC") == "" && !udcBusy("g1") {
		if err := writeConfig(g1+"/UDC", udc); err == nil {
			if verbose {
				d.logf("Stock Android USB gadget g1 rebound directly to %s", udc)
			}
		} else if verbose {
			d.logf("Could not rebind stock g1 directly: %v", err)
		}
	}
	if verbose {
		d.logf("Stock Android USB gadget: %s", readTrim(g1+"/UDC"))
	}
}

func (d *Daemon) cleanupStaleGadgetOnStart() {
	// If a previous daemon crashed while our gadget was bound, put the phone back to stock USB.
	time.Sleep(500 * time.Millisecond)
	if readTrim(filepath.Join(configfsRoot, gadgetName, "UDC")) == "" && getProp("sys.usb.config") != sessionUsbConfig {
		return
	}
	d.mu.Lock()
	busy := d.st.Busy || d.st.Session
	d.mu.Unlock()
	if busy {
		return
	}
	d.logf("Found leftover session USB state from a previous run — restoring stock USB")
	d.mu.Lock()
	// pretend we touched USB so restoreUSB does not skip the cleanup
	d.st.Session = true
	d.mu.Unlock()
	d.restoreUSB(true)
}

// Control hook that pins a socket to usb0. This is essential on a phone running Tailscale (or
// any VPN): Android's policy routing sends uid 0 traffic through tun1 even when a more specific
// route for 192.168.42.0/24 exists in the main table. Binding the socket to the device makes the
// kernel use the usb0 table instead, so the car is actually reachable.
func bindUsb0(network, address string, c syscall.RawConn) error {
	var serr error
	if err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, "usb0")
	}); err != nil {
		return err
	}
	return serr
}

func dialUsb0(network, addr string, timeout time.Duration) (net.Conn, error) {
	d := net.Dialer{Timeout: timeout, Control: bindUsb0}
	return d.Dial(network, addr)
}

// tcpOpen reports whether host:port accepts a TCP connection on usb0 within d.
func tcpOpen(host string, port int, timeout time.Duration) bool {
	addr := fmt.Sprintf("%s:%d", host, port)
	c, err := dialUsb0("tcp4", addr, timeout)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func udpNudge() {
	c, err := dialUsb0("udp4", fmt.Sprintf("%s:67", huIP), time.Second)
	if err != nil {
		return
	}
	_, _ = c.Write([]byte{0})
	_ = c.Close()
}

func (d *Daemon) waitForHU(timeout time.Duration, cancel <-chan struct{}) error {
	d.setStage("waiting_car", "Plug the phone into the car's media USB port (phone/screen icon) and switch the car display on.")
	d.logf("Waiting for the head unit at %s:%d (up to %s)…", huIP, gcfPort, timeout)
	deadline := time.Now().Add(timeout)
	lastNote := time.Now()
	for time.Now().Before(deadline) {
		if d.cancelled(cancel) {
			return fmt.Errorf("cancelled")
		}
		if tcpOpen(huIP, gcfPort, 1500*time.Millisecond) {
			d.mu.Lock()
			d.st.Link = true
			d.mu.Unlock()
			d.logf("Head unit service is reachable at %s:%d", huIP, gcfPort)
			return nil
		}
		udpNudge()
		if time.Since(lastNote) > 25*time.Second {
			lastNote = time.Now()
			d.logf("Still waiting for the car. Check: media USB port (not charge-only), display awake, phone plugged in after pressing Start.")
		}
		if !sleepCancel(1200*time.Millisecond, cancel) {
			return fmt.Errorf("cancelled")
		}
	}
	return fmt.Errorf("timed out waiting for the car — no answer on %s:%d. Is the phone in the car's media USB port and the display on?", huIP, gcfPort)
}
