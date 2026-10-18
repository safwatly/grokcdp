package main

import "testing"

func TestUsageDoesNotContactApp(t *testing.T) {
	for _, args := range [][]string{nil, {"unknown"}, {"status", "extra"}, {"probe", "extra"}, {"live"}, {"live", "maybe"}, {"select"}, {"launch", "--restart"}} {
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
