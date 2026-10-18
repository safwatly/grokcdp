package main

import (
	"context"
	"encoding/json"
	"errors"
	"grokcdp"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const (
	voiceBadArgs       = 2
	voiceCDPDown       = 3
	voiceLockBusy      = 4
	voiceLiveFailed    = 5
	voiceRoutingFailed = 6
	voiceUnsafe        = 7
)

type voiceFailure struct {
	code    int
	message string
}

func (e voiceFailure) Error() string { return e.message }
func voiceFail(code int, err error) error {
	if err == nil {
		return nil
	}
	var old voiceFailure
	if errors.As(err, &old) {
		return old
	}
	return voiceFailure{code, err.Error()}
}

var voiceState = filepath.Join(os.Getenv("HOME"), ".local/state/patchbay")

func voiceWrite(name string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	if e = os.MkdirAll(voiceState, 0700); e != nil {
		return e
	}
	p := filepath.Join(voiceState, name)
	if e = os.WriteFile(p+".tmp", append(b, '\n'), 0600); e != nil {
		return e
	}
	return os.Rename(p+".tmp", p)
}
func voiceLock() (func(), error) {
	if e := os.MkdirAll(voiceState, 0700); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(filepath.Join(voiceState, "switch.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, voiceFail(voiceLockBusy, errors.New("another voice mutation is running"))
	}
	u, e := grokcdp.Lock()
	if e != nil {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
		return nil, voiceFail(voiceLockBusy, e)
	}
	return func() { u(); syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}
func voiceHealthIdle(b []byte) bool {
	var h struct {
		OK   bool `json:"ok"`
		Call struct {
			Busy *bool `json:"busy"`
		} `json:"call"`
		Talk struct {
			Active    *bool `json:"talk_active"`
			Connected *bool `json:"webrtc_connected"`
			Page      struct {
				Live *bool `json:"live"`
			} `json:"page"`
		} `json:"talk"`
		TalkActive *bool `json:"talk_active"`
	}
	if json.Unmarshal(b, &h) != nil || !h.OK || h.Call.Busy == nil || *h.Call.Busy {
		return false
	}
	active := h.Talk.Active
	if h.TalkActive != nil {
		active = h.TalkActive
	}
	return active != nil && !*active && (h.Talk.Connected == nil || !*h.Talk.Connected) && (h.Talk.Page.Live == nil || !*h.Talk.Page.Live)
}
func voiceIdle() error {
	ctx, c := context.WithTimeout(context.Background(), 4*time.Second)
	defer c()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:8787/health", nil)
	r, e := http.DefaultClient.Do(req)
	if e != nil {
		return voiceFail(voiceUnsafe, errors.New("health unavailable; refusing live action"))
	}
	defer r.Body.Close()
	var raw json.RawMessage
	if json.NewDecoder(r.Body).Decode(&raw) != nil || !voiceHealthIdle(raw) {
		return voiceFail(voiceUnsafe, errors.New("call or Talk busy/unknown; refusing live action"))
	}
	return nil
}
func voiceGuard() error {
	if os.Getenv("GROKCDP_REQUIRE_IDLE") == "1" || os.Getenv("PATCHBAY_REQUIRE_IDLE") == "1" {
		return voiceIdle()
	}
	return nil
}
func patchbayRoute(on bool) error {
	arg := "off"
	if on {
		arg = "on"
	}
	cmd := exec.Command(filepath.Join(os.Getenv("HOME"), "bin", "patchbay"), "route", "grok", arg)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if e := cmd.Run(); e != nil {
		return voiceFail(voiceRoutingFailed, e)
	}
	return nil
}
func patchbayRouteOn() error {
	deadline := time.Now().Add(5 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		if last = patchbayRoute(true); last == nil {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return last
}
func voiceOff(c *grokcdp.Client) error {
	c.Guard = voiceGuard
	if e := c.Live(false); e != nil {
		return voiceFail(voiceLiveFailed, e)
	}
	if e := patchbayRoute(false); e != nil {
		return e
	}
	return nil
}
func voiceSwitch(c *grokcdp.Client, query string) (result map[string]any, err error) {
	s, e := c.Snapshot()
	if e != nil {
		return nil, voiceFail(voiceCDPDown, e)
	}
	b, e := grokcdp.Match(s.Bots, query)
	if e != nil {
		return nil, voiceFail(voiceBadArgs, e)
	}
	started := time.Now()
	defer func() {
		result = map[string]any{"bot": b.Name, "ok": err == nil, "duration_ms": time.Since(started).Milliseconds(), "time": time.Now().UTC()}
		if err != nil {
			result["error"] = err.Error()
		}
		if logs := c.MediaErrors(); len(logs) > 0 {
			result["media_diagnostics"] = logs
		}
		_ = voiceWrite("last-switch.json", result)
		f, x := os.OpenFile(filepath.Join(voiceState, "switches.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if x == nil {
			_ = json.NewEncoder(f).Encode(result)
			_ = f.Close()
		}
	}()
	for attempt := 1; attempt <= 3; attempt++ {
		if e = voiceOff(c); e != nil {
			return nil, e
		}
		if e = voiceGuard(); e != nil {
			return nil, e
		}
		if e = c.SelectBot(b.Name); e != nil {
			return nil, voiceFail(voiceLiveFailed, e)
		}
		if e = c.WatchMediaErrors(); e != nil {
			return nil, voiceFail(voiceCDPDown, e)
		}
		if e = c.Live(true); e != nil {
			if attempt == 3 {
				return nil, voiceFail(voiceLiveFailed, e)
			}
			time.Sleep(time.Duration(attempt) * time.Second)
			continue
		}
		if e = patchbayRouteOn(); e == nil {
			return nil, nil
		}
		_ = voiceOff(c)
		if attempt == 3 {
			return nil, e
		}
		time.Sleep(time.Duration(attempt) * time.Second)
	}
	return nil, voiceFail(voiceLiveFailed, errors.New("switch failed"))
}
func voiceRun(args []string) (any, int, error) {
	if len(args) == 0 {
		return nil, 2, errors.New("usage: grokcdp voice <bot>|off|status")
	}
	if args[0] == "status" {
		if len(args) != 1 {
			return nil, 2, errors.New("voice status takes no arguments")
		}
		c, e := grokcdp.Open()
		if e != nil {
			return map[string]any{"cdp_up": false}, voiceCDPDown, e
		}
		defer c.Close()
		v, e := c.Status()
		return v, voiceCDPDown, e
	}
	u, e := voiceLock()
	if e != nil {
		return nil, voiceLockBusy, e
	}
	defer u()
	c, e := grokcdp.Open()
	if e != nil {
		return nil, voiceCDPDown, e
	}
	defer c.Close()
	if args[0] == "off" {
		if len(args) != 1 {
			return nil, 2, errors.New("voice off takes no arguments")
		}
		e = voiceOff(c)
		return map[string]any{"off": e == nil}, voiceLiveFailed, e
	}
	if len(args) != 1 {
		return nil, 2, errors.New("voice takes one bot name")
	}
	v, e := voiceSwitch(c, args[0])
	return v, voiceLiveFailed, e
}
func voiceExit(err error, fallback int) int {
	var f voiceFailure
	if errors.As(err, &f) {
		return f.code
	}
	return fallback
}
func voiceUsage() string {
	return "grokcdp voice <bot> [--json] | grokcdp voice off | grokcdp voice status"
}
