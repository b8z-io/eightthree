package main

import (
	"embed"
	"os"
)

// The exploit payloads and tiny head-unit helper are embedded in the daemon binary so the
// phone app is self-contained once the daemon has been installed.
//
// PwnKit source: MBUX-NTG6-Toolkit (GPL-3.0), pwnkit_gconv.c.
// rui_helper.c: original helper for this project, built static for aarch64 Linux.
//
//go:embed assets/pwnkit-gconv.so assets/pwnkit-launcher assets/rui_helper
//go:embed assets/reverse-shell.nonl assets/whitelist-dialback.nonl assets/whitelist-inbound.nonl
//go:embed assets/root-channel.sh assets/systemd-root-channel.sh assets/pivot-channel.sh assets/pivot-fullcaps.sh assets/payload-fullcaps.sh
var assets embed.FS

func assetBytes(name string) []byte {
	b, err := assets.ReadFile("assets/" + name)
	if err != nil {
		// Embedded assets are compile-time checked; this only fires if the binary was built badly.
		fatalf("embedded asset %s missing: %v", name, err)
	}
	return b
}

func writeTempAsset(dir, name string, data []byte) (string, error) {
	path := dir + "/" + name
	if err := os.WriteFile(path, data, 0755); err != nil {
		return "", err
	}
	_ = os.Chmod(path, 0755)
	return path, nil
}
