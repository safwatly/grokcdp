package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUsageDoesNotContactApp(t *testing.T) {
	for _, args := range [][]string{nil, {"unknown"}, {"status", "extra"}, {"probe", "extra"}, {"live"}, {"live", "maybe"}, {"select"}, {"launch", "--restart"}, {"attach"}, {"attach", "bot"}, {"attach", "bot", "/no/such/file.opus"}, {"attach", "bot", "clip.opus", "--text"}, {"attach", "--unknown", "bot", "clip.opus"}} {
		_, code, e := run(args)
		if e == nil || code != 2 {
			t.Errorf("%v: code=%d err=%v", args, code, e)
		}
	}
}
func TestConservativeHealth(t *testing.T) {
	for _, tc := range []struct {
		s    string
		want bool
	}{
		{`{"ok":true,"call":{"busy":false},"talk":{"talk_active":false}}`, true},
		{`{"ok":true,"call":{"busy":false}}`, false},
		{`{"ok":true,"call":{"busy":false},"talk":{"talk_active":true}}`, false},
		{`{"ok":true,"call":{"busy":true},"talk":{"talk_active":false}}`, false},
		{`{"ok":true,"call":{"busy":false},"talk":{"talk_active":false,"page":{"live":true}}}`, false},
		{`{"ok":true,"call":{"busy":false},"talk":{"talk_active":false},"talk_active":true}`, false},
		{`garbage`, false},
	} {
		if healthIdle([]byte(tc.s)) != tc.want {
			t.Fatal(tc.s)
		}
	}
}

func TestParseAttachArgs(t *testing.T) {
	got, err := parseAttachArgs([]string{"Alpha", "clip.opus", "--text", "voicemail", "--dry-run"})
	if err != nil || got.bot != "Alpha" || got.file != "clip.opus" || got.text != "voicemail" || !got.dryRun {
		t.Fatalf("%+v %v", got, err)
	}
	got, err = parseAttachArgs([]string{"--no-send", "bot-1", "note.wav", "--text=caption"})
	if err != nil || got.bot != "bot-1" || got.file != "note.wav" || got.text != "caption" || !got.dryRun {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAttachMissingFileDoesNotContactApp(t *testing.T) {
	_, code, err := run([]string{"attach", "Alpha", filepath.Join(t.TempDir(), "missing.opus")})
	if err == nil || code != 2 {
		t.Fatalf("code=%d err=%v", code, err)
	}
}

func TestAttachRejectsDirectory(t *testing.T) {
	dir := t.TempDir()
	_, code, err := run([]string{"attach", "Alpha", dir})
	if err == nil || code != 2 {
		t.Fatalf("code=%d err=%v", code, err)
	}
}

func TestAttachEmptyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "empty.opus")
	if err := os.WriteFile(p, nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, code, err := run([]string{"attach", "Alpha", p})
	if err == nil || code != 2 {
		t.Fatalf("code=%d err=%v", code, err)
	}
}
