package main

import (
	"io"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPatchAAPContent(t *testing.T) {
	in := "# comment\r\n[ScreenInfo]\r\nscreenWidth=1200\r\nscreenHeight=720\r\ndensity = 360\r\n[ScreenInfo720]\r\nscreenWidth=1280\r\ndisplayWidth=1280\r\nactualDensity=300\r\npixelAspectRatio=1.5\r\nother=keep\r\n"
	out, changed, seen := patchAAPContent([]byte(in), true)
	if changed != 7 {
		t.Fatalf("changed=%d, want 7 (6 existing fields + ScreenInfo1080)\n%s", changed, out)
	}
	s := string(out)
	for _, want := range []string{"screenWidth=1920\r\n", "displayWidth=1920\r\n", "density = 240\r\n", "actualDensity=200\r\n", "pixelAspectRatio=1.0\r\n", "other=keep\r\n", "# comment\r\n", "[ScreenInfo1080]\n", "screenHeight=1080\n", "verticalMargin=360\n", "horizontalMargin=0\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q\n%s", want, s)
		}
	}
	if seen["ScreenInfo.screenWidth"] != "1200" {
		t.Errorf("seen ScreenInfo.screenWidth=%q, want 1200", seen["ScreenInfo.screenWidth"])
	}
	if seen["ScreenInfo720.screenWidth"] != "1280" {
		t.Errorf("seen ScreenInfo720.screenWidth=%q, want 1280", seen["ScreenInfo720.screenWidth"])
	}
	// Existing sections must keep 1920x720; only the hidden 1080 profile is 1080 tall.
	if strings.Contains(s, "[ScreenInfo]\r\nscreenWidth=1920\r\nscreenHeight=1080") {
		t.Errorf("normal ScreenInfo section was given 1080 height\n%s", s)
	}
	// Idempotent.
	out2, changed2, _ := patchAAPContent(out, true)
	if changed2 != 0 {
		t.Errorf("second pass changed %d fields, want 0\n%s", changed2, out2)
	}
	// add1080=false leaves the hidden section out.
	no1080, changed3, _ := patchAAPContent([]byte(in), false)
	if changed3 != 6 || strings.Contains(string(no1080), "[ScreenInfo1080]") {
		t.Errorf("add1080=false: changed=%d, has1080=%v", changed3, strings.Contains(string(no1080), "[ScreenInfo1080]"))
	}
}

func TestPatchAAPContentReusesExisting1080Section(t *testing.T) {
	in := "[ScreenInfo]\nscreenWidth=1280\nscreenHeight=720\n[ScreenInfo1080]\nscreenWidth=1800\nscreenHeight=900\nverticalMargin=100\n"
	out, changed, seen := patchAAPContent([]byte(in), true)
	if changed != 4 {
		t.Fatalf("changed=%d, want 4\n%s", changed, out)
	}
	s := string(out)
	if strings.Count(s, "[ScreenInfo1080]") != 1 {
		t.Errorf("duplicate ScreenInfo1080 section\n%s", s)
	}
	for _, want := range []string{"[ScreenInfo1080]\nscreenWidth=1920\nscreenHeight=1080\nverticalMargin=360\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q\n%s", want, s)
		}
	}
	if seen["ScreenInfo1080"] == "added" {
		t.Errorf("existing section should not be marked added")
	}
}

func TestParseHelperScan(t *testing.T) {
	raw := "RESULT=OK\nSTATE=STOCK\nPAIRS=3\nXREF=0x47a31c\nANCHOR=0x1110830\n" +
		"SITE off=4694960 va=0x47a3e0 kind=W old=0x5280a002 new=0x5280f002 from=1280 to=1920\n" +
		"SITE off=4694964 va=0x47a3e4 kind=H old=0x52805801 new=0x52805a01 from=704 to=720\n"
	hs := parseHelperScan(raw)
	if !hs.ok || hs.state != "stock" || hs.pairs != 3 || len(hs.sites) != 2 {
		t.Fatalf("unexpected parse: %+v", hs)
	}
	if hs.sites[0].Offset != 4694960 || hs.sites[0].Kind != "W" || hs.sites[0].From != 1280 || hs.sites[0].To != 1920 {
		t.Errorf("bad site 0: %+v", hs.sites[0])
	}
	unsup := parseHelperScan("RESULT=OK\nSTATE=UNSUPPORTED\nPAIRS=0\nRESULT=ERR REASON=LAYOUT_NOT_RECOGNISED pairs=0\n")
	if unsup.ok || unsup.state != "unsupported" {
		t.Errorf("unsupported parse wrong: %+v", unsup)
	}
}

func startPipeShell(t *testing.T) (*ShellConn, func()) {
	t.Helper()
	server, client := net.Pipe()
	cmd := exec.Command("/bin/sh")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(stdin, server) }()
	go func() { _, _ = io.Copy(server, stdout) }()
	sc := newShellConn(client, nil)
	return sc, func() {
		sc.Close()
		_ = server.Close()
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
}

func TestShellConnMarksClosedOnPeerHangup(t *testing.T) {
	server, client := net.Pipe()
	sc := newShellConn(client, nil)
	_ = server.Close()
	if _, err := sc.Exec("echo hi", time.Second); err == nil {
		t.Fatal("Exec succeeded on closed peer")
	}
	if !sc.Closed() {
		t.Fatal("ShellConn was not marked closed after socket error")
	}
}

func TestShellConnExecPushRead(t *testing.T) {
	sc, done := startPipeShell(t)
	defer done()

	out, err := sc.Exec("echo hello; printf 'a\\nb\\n'", 5*time.Second)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if strings.TrimSpace(out) != "hello\na\nb" {
		t.Fatalf("Exec output = %q", out)
	}

	data := make([]byte, 9000)
	for i := range data {
		data[i] = byte('A' + i%26)
	}
	tmp := t.TempDir() + "/pushed.bin"
	got, err := sc.PushFile(tmp, data, "644", 10*time.Second)
	if err != nil {
		t.Fatalf("PushFile: %v", err)
	}
	if got != md5hex(data) {
		t.Fatalf("PushFile md5=%s want %s", got, md5hex(data))
	}
	back, err := sc.ReadFile(tmp, 20000)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(back) != string(data) {
		t.Fatalf("round-trip mismatch: got %d bytes, want %d", len(back), len(data))
	}
	md5, err := sc.MD5(tmp)
	if err != nil || md5 != md5hex(data) {
		t.Fatalf("MD5: %q %v", md5, err)
	}
}
