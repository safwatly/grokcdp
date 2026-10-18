package grokcdp

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Lock serializes UI mutations across the grokcdp CLI and its orchestrators.
func Lock() (func(), error) {
	if err := os.MkdirAll(StateDir(), 0700); err != nil {
		return nil, err
	}
	f, e := os.OpenFile(filepath.Join(StateDir(), "mutation.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("Grok UI mutation lock busy")
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func (c *Client) SelectBot(query string) error {
	s, e := c.Snapshot()
	if e != nil {
		return e
	}
	b, e := Match(s.Bots, query)
	if e != nil {
		return e
	}
	if s.Live {
		return errors.New("turn live off before selecting a bot")
	}
	if e = c.Clear(); e != nil {
		return e
	}
	if e = c.Select(b); e != nil {
		return e
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		s, e = c.Snapshot()
		if e != nil {
			return e
		}
		if strings.EqualFold(s.SelectedBot, b.Name) {
			return c.Clear()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("selected bot did not become ready")
}

// Live clears the composer and clicks only the voice controls. It never sends text.
func (c *Client) Live(on bool) error {
	s, e := c.Snapshot()
	if e != nil {
		return e
	}
	if !on {
		if s.Live {
			if e = c.Hangup(); e != nil {
				return e
			}
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			s, e = c.Snapshot()
			if e != nil {
				return e
			}
			if !s.Live {
				return c.Clear()
			}
			time.Sleep(100 * time.Millisecond)
		}
		return errors.New("Hang up remains visible")
	}
	if s.Live {
		return c.Clear()
	}
	if e = c.Clear(); e != nil {
		return e
	}
	ready := time.Now().Add(4 * time.Second)
	for time.Now().Before(ready) {
		s, e = c.Snapshot()
		if e != nil {
			return e
		}
		if s.Start && s.ComposerLength == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !s.Start || s.ComposerLength != 0 {
		return errors.New("empty composer/start voice control unavailable")
	}
	if e = c.Start(); e != nil {
		return e
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		s, e = c.Snapshot()
		if e != nil {
			return e
		}
		if s.Live {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Best-effort cleanup if connection became active at the deadline.
	_ = c.Live(false)
	return errors.New("voice did not connect within 15 seconds")
}

func ListenerLoopback(b []byte) bool {
	found := false
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		host, port, e := net.SplitHostPort(f[3])
		if e != nil || port != "9230" {
			continue
		}
		found = true
		if host != "127.0.0.1" {
			return false
		}
	}
	return found
}
func (c *Client) Selftest() (map[string]bool, error) {
	s, e := c.Snapshot()
	if e != nil {
		return nil, e
	}
	b, e := exec.Command("ss", "-H", "-ltn", "sport = :9230").Output()
	checks := map[string]bool{"selectors": s.Composer && (s.Start || s.Live || s.ComposerLength > 0), "cdp_loopback": e == nil && ListenerLoopback(b)}
	for _, ok := range checks {
		if !ok {
			return checks, errors.New("Grok CDP selftest failed")
		}
	}
	return checks, nil
}
func (c *Client) Status() (map[string]any, error) {
	s, e := c.Snapshot()
	return map[string]any{"cdp_up": e == nil, "app_version": c.Version, "selected_bot": s.SelectedBot, "live": s.Live, "composer_length": s.ComposerLength, "bots": s.Bots}, e
}

// MediaProbe reports the renderer's visible audio-input devices and its
// microphone permission without opening a capture stream. It is deliberately
// read-only so it is safe to run while diagnosing a voice-start failure.
func (c *Client) MediaProbe() (map[string]any, error) {
	var v map[string]any
	e := c.Eval(`(async()=>{const devices=(await navigator.mediaDevices.enumerateDevices()).filter(d=>d.kind==='audioinput').map(d=>({kind:d.kind,deviceId:d.deviceId,label:d.label,groupId:d.groupId}));let microphone='unsupported';try{microphone=(await navigator.permissions.query({name:'microphone'})).state}catch(_){}return {secure_context:isSecureContext,media_devices:devices,microphone_permission:microphone}})()`, &v)
	return v, e
}
