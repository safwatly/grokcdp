package grokcdp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func StateDir() string { return filepath.Join(os.Getenv("HOME"), ".local/state/grokcdp") }
func AppPIDs() []int {
	out := []int{}
	paths, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, p := range paths {
		b, e := os.ReadFile(p)
		if e != nil {
			continue
		}
		a := strings.Split(string(b), "\x00")
		if len(a) == 0 || !strings.Contains(a[0], "grok-bot") || strings.Contains(string(b), "--type=") {
			continue
		}
		if a[0] != "/opt/Grok Bot/grok-bot" && a[0] != "/usr/bin/grok-bot" && a[0] != "grok-bot" {
			continue
		}
		n, _ := strconv.Atoi(filepath.Base(filepath.Dir(p)))
		out = append(out, n)
	}
	return out
}
func Launch(restart bool, idle func() error) (any, error) {
	if err := os.MkdirAll(StateDir(), 0700); err != nil {
		return nil, err
	}
	if idle == nil {
		idle = func() error { return errors.New("launch requires an idle authorization callback") }
	}
	if c, e := Open(); e == nil {
		defer c.Close()
		return map[string]any{"running": true, "cdp_up": true, "restarted": false}, nil
	}
	pids := AppPIDs()
	if len(pids) > 0 && !restart {
		return nil, (errors.New("app is running without CDP; launch --restart requires idle health"))
	}
	if e := idle(); e != nil {
		return nil, e
	}
	if len(pids) > 0 {
		if _, e := os.Stat(filepath.Join(StateDir(), "restart-used")); e == nil {
			return nil, (errors.New("automatic app restart already used; inspect app before resetting restart-used"))
		}
		if e := os.WriteFile(filepath.Join(StateDir(), "restart-used"), []byte(time.Now().UTC().Format(time.RFC3339)), 0600); e != nil {
			return nil, e
		}
		for _, pid := range pids {
			p, _ := os.FindProcess(pid)
			p.Signal(syscall.SIGTERM)
		}
		deadline := time.Now().Add(5 * time.Second)
		for len(AppPIDs()) > 0 && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
		if len(AppPIDs()) > 0 {
			return nil, (errors.New("app did not exit; refusing another instance"))
		}
	}
	if e := idle(); e != nil {
		return nil, e
	}
	log, e := os.OpenFile(filepath.Join(StateDir(), "app.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if e != nil {
		return nil, e
	}
	defer log.Close()
	cmd := exec.Command("/usr/bin/grok-bot", "--remote-debugging-port=9230", "--remote-debugging-address=127.0.0.1")
	cmd.Env = append(os.Environ(), "DISPLAY=:0", "XAUTHORITY="+xauthority(), "XDG_RUNTIME_DIR=/run/user/1000", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout = log
	cmd.Stderr = log
	if e = cmd.Start(); e != nil {
		return nil, (errors.New("failed to start Grok Bot"))
	}
	go cmd.Wait()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if c, e := Open(); e == nil {
			c.Close()
			return map[string]any{"running": true, "cdp_up": true, "restarted": len(pids) > 0}, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil, (errors.New("app launched but CDP did not become available"))
}

// xauthority returns the X authority file: $XAUTHORITY when set, otherwise
// ~/.Xauthority for the current user.
func xauthority() string {
	if x := os.Getenv("XAUTHORITY"); x != "" {
		return x
	}
	return filepath.Join(os.Getenv("HOME"), ".Xauthority")
}
