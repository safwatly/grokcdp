package grokcdp

import (
	"encoding/json"
	"testing"
)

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
	ids := []Bot{{Name: "Alpha", ID: "bot-1"}, {Name: "Beta", ID: "bot-2"}}
	m, e = Match(ids, "bot-2")
	if e != nil || m.Name != "Beta" {
		t.Fatal(m, e)
	}
}

func TestStartVoiceSelectorAcceptsCurrentLabel(t *testing.T) {
	if startVoiceSelector != `button[aria-label="Start voice chat"],button[aria-label="Start voice input"]` {
		t.Fatalf("start selector = %s", startVoiceSelector)
	}
}

func TestMediaLogCollectionIsStructural(t *testing.T) {
	c := &Client{}
	c.recordMediaLog("Log.entryAdded", json.RawMessage(`{"entry":{"text":"getUserMedia failed"}}`))
	c.recordMediaLog("Log.entryAdded", json.RawMessage(`{"entry":{"text":"unrelated page content"}}`))
	got := c.MediaErrors()
	if len(got) != 1 || got[0] != "Log.entryAdded" {
		t.Fatalf("media logs = %#v", got)
	}
}
