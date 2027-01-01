package main

import (
	"bytes"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var shellSeq int64

// ShellConn wraps one raw reverse-shell TCP connection to the head unit. It frames each
// command with markers assembled by shell variables so the echoed command line never contains
// the literal marker: only real command output can end a read.
type ShellConn struct {
	conn   net.Conn
	mu     sync.Mutex
	buf    []byte
	id     int64
	cancel <-chan struct{}
	closed atomic.Bool
}

func newShellConn(c net.Conn, cancel <-chan struct{}) *ShellConn {
	return &ShellConn{conn: c, id: atomic.AddInt64(&shellSeq, 1), cancel: cancel}
}

func (s *ShellConn) Close() {
	if s == nil {
		return
	}
	s.closed.Store(true)
	_ = s.conn.Close()
}

func (s *ShellConn) Closed() bool {
	return s == nil || s.closed.Load()
}

func (s *ShellConn) Exec(cmd string, timeout time.Duration) (string, error) {
	if s == nil || s.closed.Load() {
		return "", fmt.Errorf("shell is closed")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	seq := atomic.AddInt64(&shellSeq, 1)
	tag := fmt.Sprintf("%d_%d", s.id, seq)
	startMark := "@@SO_" + tag + "@@"
	endMark := "@@EO_" + tag + "@@"
	line := "A=@@; B=@@; echo ${A}SO_" + tag + "${B}; " + cmd + "; echo ${A}EO_" + tag + "${B}\n"
	if _, err := s.conn.Write([]byte(line)); err != nil {
		s.Close()
		return "", err
	}
	deadline := time.Now().Add(timeout)
	endBytes := []byte(endMark)
	startBytes := []byte(startMark)
	for {
		if s.cancel != nil {
			select {
			case <-s.cancel:
				return "", fmt.Errorf("cancelled")
			default:
			}
		}
		// Read in short slices so cancellation is responsive even during long commands.
		slice := time.Now().Add(500 * time.Millisecond)
		if slice.After(deadline) {
			slice = deadline
		}
		_ = s.conn.SetReadDeadline(slice)
		tmp := make([]byte, 32768)
		n, err := s.conn.Read(tmp)
		if n > 0 {
			s.buf = append(s.buf, tmp[:n]...)
			if len(s.buf) > 8*1024*1024 {
				// Keep memory bounded; a runaway command is not worth carrying forever.
				s.buf = s.buf[len(s.buf)-4*1024*1024:]
			}
			if idx := bytes.Index(s.buf, endBytes); idx >= 0 {
				out := ""
				body := s.buf[:idx]
				if si := bytes.LastIndex(body, startBytes); si >= 0 {
					out = string(body[si+len(startBytes) : idx])
				} else {
					out = string(body)
				}
				s.buf = append([]byte(nil), s.buf[idx+len(endBytes):]...)
				return out, nil
			}
		}
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				if time.Now().After(deadline) {
					return "", fmt.Errorf("timeout after %s waiting for command output", timeout)
				}
				continue
			}
			s.Close()
			if err == io.EOF {
				return "", fmt.Errorf("shell connection closed")
			}
			return "", err
		}
	}
}

func sq(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func md5hex(b []byte) string {
	h := md5.Sum(b)
	return hex.EncodeToString(h[:])
}

// PushFile uploads a (small) file over the shell using base64 in batches. It returns the
// md5 reported by the head unit and verifies it matches.
func (s *ShellConn) PushFile(remote string, data []byte, mode string, timeout time.Duration) (string, error) {
	if mode == "" {
		mode = "755"
	}
	want := md5hex(data)
	// If the exact file is already staged (for example by an earlier session or as a root-owned
	// copy in sticky /tmp), reuse it instead of failing on a permission-denied overwrite.
	if pre, err := s.Exec("md5sum "+sq(remote)+" 2>/dev/null; [ -x "+sq(remote)+" ] && echo __X__ || true", 8*time.Second); err == nil {
		if strings.Contains(pre, want) && (mode == "644" || strings.Contains(pre, "__X__")) {
			return want, nil
		}
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	// Unique temp name: uid-1013 shells cannot remove root-owned files left in sticky /tmp.
	tmp := fmt.Sprintf("/tmp/.ntg6_%d.b64", time.Now().UnixNano())
	const chunk = 2000
	const batchesPerExec = 8
	for off := 0; off < len(b64); off += chunk * batchesPerExec {
		var sb strings.Builder
		for c := 0; c < batchesPerExec && off+c*chunk < len(b64); c++ {
			part := b64[off+c*chunk : min(off+(c+1)*chunk, len(b64))]
			sb.WriteString("echo -n " + sq(part) + " >> " + sq(tmp) + "; ")
		}
		sb.WriteString("echo PUSH_OK")
		if _, err := s.Exec(sb.String(), timeout); err != nil {
			_, _ = s.Exec("rm -f "+sq(tmp), 5*time.Second)
			return "", fmt.Errorf("upload %s: %w", remote, err)
		}
	}
	cmd := "if base64 -d " + sq(tmp) + " > " + sq(remote) + " 2>/tmp/.ntg6_err; then chmod " + mode + " " + sq(remote) + " && md5sum " + sq(remote) + " && wc -c " + sq(remote) + "; else echo WRITE_FAILED; cat /tmp/.ntg6_err; fi; rm -f " + sq(tmp) + " /tmp/.ntg6_err"
	out, err := s.Exec(cmd, 30*time.Second)
	if err != nil {
		return "", err
	}
	if !strings.Contains(out, want) {
		return "", fmt.Errorf("upload %s failed checksum (wanted %s, got %q)", remote, want, strings.TrimSpace(out))
	}
	return want, nil
}

// PushText is PushFile for scripts/small config files.
func (s *ShellConn) PushText(remote string, text string, mode string, timeout time.Duration) error {
	_, err := s.PushFile(remote, []byte(text), mode, timeout)
	return err
}

func (s *ShellConn) ReadFile(remote string, maxBytes int) ([]byte, error) {
	cmd := "if [ -f " + sq(remote) + " ]; then echo __FILE_OK__; base64 " + sq(remote) + "; else echo __FILE_MISSING__; fi"
	out, err := s.Exec(cmd, 25*time.Second)
	if err != nil {
		return nil, err
	}
	if strings.Contains(out, "__FILE_MISSING__") {
		return nil, os.ErrNotExist
	}
	i := strings.Index(out, "__FILE_OK__")
	if i < 0 {
		return nil, fmt.Errorf("read %s: unexpected shell output %q", remote, truncate(out, 160))
	}
	body := out[i+len("__FILE_OK__"):]
	// base64 from busybox/coreutils is line wrapped; strip all whitespace. Stop at any
	// non-base64 diagnostic line (for example "base64: ...").
	var clean strings.Builder
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		ok := true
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
	raw, err := base64.StdEncoding.DecodeString(clean.String())
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", remote, err)
	}
	if maxBytes > 0 && len(raw) > maxBytes {
		return nil, fmt.Errorf("%s is larger than expected (%d bytes)", remote, len(raw))
	}
	return raw, nil
}

var md5re = regexp.MustCompile(`[0-9a-f]{32}`)

func (s *ShellConn) MD5(remote string) (string, error) {
	out, err := s.Exec("md5sum "+sq(remote)+" 2>/dev/null || true", 20*time.Second)
	if err != nil {
		return "", err
	}
	m := md5re.FindString(out)
	if m == "" {
		return "", fmt.Errorf("no md5 for %s", remote)
	}
	return m, nil
}

func (s *ShellConn) FileExists(remote string) bool {
	out, err := s.Exec("[ -f "+sq(remote)+" ] && echo __Y__ || echo __N__", 10*time.Second)
	return err == nil && strings.Contains(out, "__Y__")
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " / ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
