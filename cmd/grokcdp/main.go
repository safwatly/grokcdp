package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"grokcdp"
	"net/http"
	"os"
	"time"
)

func healthIdle(b []byte) bool {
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
	if (h.Talk.Active != nil && *h.Talk.Active) || (h.TalkActive != nil && *h.TalkActive) {
		return false
	}
	inactive := h.Talk.Active != nil && !*h.Talk.Active
	if h.TalkActive != nil {
		inactive = !*h.TalkActive
	}
	if !inactive {
		return false
	}
	if h.Talk.Connected != nil && *h.Talk.Connected {
		return false
	}
	if h.Talk.Page.Live != nil && *h.Talk.Page.Live {
		return false
	}
	return true
}
func idle() error {
	ctx, c := context.WithTimeout(context.Background(), 4*time.Second)
	defer c()
	req, _ := http.NewRequestWithContext(ctx, "GET", healthURL(), nil)
	r, e := http.DefaultClient.Do(req)
	if e != nil {
		return (errors.New("health unavailable; refusing live action"))
	}
	defer r.Body.Close()
	var raw json.RawMessage
	if json.NewDecoder(r.Body).Decode(&raw) != nil || !healthIdle(raw) {
		return (errors.New("call or Talk busy/unknown; refusing live action"))
	}
	return nil
}

func run(args []string) (any, int, error) {
	if len(args) > 0 && args[0] == "voice" {
		return voiceRun(args[1:])
	}
	if len(args) == 0 {
		return nil, 2, errors.New("usage: grokcdp launch|bots|select <bot>|live on|off|status|probe|selftest|voice")
	}
	cmd := args[0]
	args = args[1:]
	valid := false
	switch cmd {
	case "launch", "bots", "status", "probe", "selftest":
		valid = len(args) == 0
	case "select":
		valid = len(args) == 1
	case "live":
		valid = len(args) == 1 && (args[0] == "on" || args[0] == "off")
	}
	if !valid {
		return nil, 2, errors.New("invalid command or arguments")
	}
	if cmd == "select" || cmd == "live" || cmd == "launch" {
		unlock, e := grokcdp.Lock()
		if e != nil {
			return nil, 4, e
		}
		defer unlock()
	}
	if cmd == "launch" {
		v, e := grokcdp.Launch(false, idle)
		return v, 3, e
	}
	c, e := grokcdp.Open()
	if e != nil {
		return map[string]any{"cdp_up": false}, 3, e
	}
	defer c.Close()
	if os.Getenv("GROKCDP_REQUIRE_IDLE") == "1" {
		c.Guard = idle
	}
	switch cmd {
	case "status":
		v, e := c.Status()
		return v, 3, e
	case "probe":
		v, e := c.MediaProbe()
		return v, 3, e
	case "bots":
		s, e := c.Snapshot()
		return s.Bots, 3, e
	case "selftest":
		checks, e := c.Selftest()
		return map[string]any{"checks": checks, "app_version": c.Version, "ok": e == nil}, 5, e
	case "select":
		s, e := c.Snapshot()
		if e != nil {
			return nil, 3, e
		}
		if _, e = grokcdp.Match(s.Bots, args[0]); e != nil {
			return nil, 2, e
		}
		e = c.SelectBot(args[0])
		return map[string]any{"selected": e == nil}, 5, e
	case "live":
		e = c.Live(args[0] == "on")
		return map[string]any{"ok": e == nil, "live": args[0] == "on"}, 5, e
	}
	return nil, 2, errors.New("invalid command")
}
func main() {
	args := []string{}
	for _, a := range os.Args[1:] {
		if a != "--json" {
			args = append(args, a)
		}
	}
	v, code, e := run(args)
	if e == nil {
		code = 0
	} else {
		code = voiceExit(e, code)
		fmt.Fprintln(os.Stderr, e)
		if v == nil {
			v = map[string]any{"ok": false, "exit_code": code, "error": e.Error()}
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.Encode(v)
	os.Exit(code)
}

// healthURL is the hub health endpoint checked before guarded live actions.
// Set GROKCDP_HEALTH_URL to override the loopback default.
func healthURL() string {
	if u := os.Getenv("GROKCDP_HEALTH_URL"); u != "" {
		return u
	}
	return "http://127.0.0.1:8787/health"
}
