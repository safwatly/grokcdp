package grokcdp

import "testing"

func TestListenerLoopback(t *testing.T) {
	for _, tc := range []struct {
		s    string
		want bool
	}{
		{"LISTEN 0 10 127.0.0.1:9230 0.0.0.0:*", true},
		{"LISTEN 0 10 0.0.0.0:9230 0.0.0.0:*", false},
		{"LISTEN 0 10 [::]:9230 [::]:*", false},
		{"LISTEN 0 10 127.0.0.1:9230 0.0.0.0:*\nLISTEN 0 10 0.0.0.0:9230 0.0.0.0:*", false},
		{"LISTEN 0 10 127.0.0.1:1234 0.0.0.0:*", false}, {"", false},
	} {
		if got := ListenerLoopback([]byte(tc.s)); got != tc.want {
			t.Errorf("%q: %v", tc.s, got)
		}
	}
}
func TestMutationLock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	unlock, e := Lock()
	if e != nil {
		t.Fatal(e)
	}
	if u, e := Lock(); e == nil {
		u()
		t.Fatal("second mutation acquired lock")
	}
	unlock()
	u, e := Lock()
	if e != nil {
		t.Fatal(e)
	}
	u()
}
func TestBlankBot(t *testing.T) {
	if _, e := Match([]Bot{{Name: "Suzie"}}, ""); e == nil {
		t.Fatal("blank accepted")
	}
}
