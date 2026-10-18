package grokcdp

import "testing"

func TestBotParsing(t *testing.T) {
	if BotName("Suzie, Main Bot") != "Suzie" {
		t.Fatal("parse")
	}
	b := []Bot{{Name: "Suzie"}, {Name: "Sunny"}, {Name: "Cup"}}
	if _, e := Match(b, "su"); e == nil {
		t.Fatal("ambiguous allowed")
	}
	m, e := Match(b, "cUP")
	if e != nil || m.Name != "Cup" {
		t.Fatal(m, e)
	}
	if _, e = Match(b, "missing"); e == nil {
		t.Fatal("unknown allowed")
	}
}
