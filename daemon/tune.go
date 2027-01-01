package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const tunePath = "/data/local/tmp/ntg6d.tune.json"

// Tune holds the optional Android Auto / input / audio tweaks exposed in the app. They are
// stored on the phone so they survive helper restarts and are re-applied whenever the INIs
// are patched (test, persist, tune, or revert of a test patch).
type Tune struct {
	TouchMode string `json:"touch_mode"` // "stock" (1280x720) or "display" (1920x720)
	AAC       bool   `json:"aac"`        // [Generic] enableAACSupport
	Density   string `json:"density"`    // "compact", "normal", "large"
}

func defaultTune() Tune {
	return Tune{TouchMode: "stock", AAC: false, Density: "normal"}
}

func normalizeTune(t Tune) Tune {
	if t.TouchMode != "display" && t.TouchMode != "stock" {
		t.TouchMode = "stock"
	}
	switch t.Density {
	case "compact", "normal", "large":
	default:
		t.Density = "normal"
	}
	return t
}

func loadTune() Tune {
	t := defaultTune()
	b, err := os.ReadFile(tunePath)
	if err != nil {
		return t
	}
	_ = json.Unmarshal(b, &t)
	return normalizeTune(t)
}

func saveTune(t Tune) error {
	t = normalizeTune(t)
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := tunePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, tunePath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func parseTuneUpdate(cur Tune, key, val string) (Tune, error) {
	key = strings.ToLower(strings.TrimSpace(key))
	val = strings.ToLower(strings.TrimSpace(val))
	next := cur
	switch key {
	case "touch":
		switch val {
		case "display", "1920", "1920x720", "on", "true":
			next.TouchMode = "display"
		case "stock", "1280", "1280x720", "off", "false":
			next.TouchMode = "stock"
		default:
			return cur, fmt.Errorf("touch must be display or stock")
		}
	case "aac":
		switch val {
		case "on", "true", "1", "yes":
			next.AAC = true
		case "off", "false", "0", "no":
			next.AAC = false
		default:
			return cur, fmt.Errorf("aac must be on or off")
		}
	case "density":
		switch val {
		case "compact", "normal", "large":
			next.Density = val
		default:
			return cur, fmt.Errorf("density must be compact, normal or large")
		}
	default:
		return cur, fmt.Errorf("unknown tune key %q (use touch, aac or density)", key)
	}
	return normalizeTune(next), nil
}

func (d *Daemon) getTune() Tune {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st.Tune
}

func (d *Daemon) setTune(t Tune) {
	d.mu.Lock()
	d.st.Tune = t
	d.st.UpdatedAt = 1
	d.mu.Unlock()
}

func (d *Daemon) takeTuneRollback() Tune {
	d.mu.Lock()
	defer d.mu.Unlock()
	prev := d.tuneRollback
	d.tuneRollbackSet = false
	return prev
}
