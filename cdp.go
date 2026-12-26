// Package cdp controls bot selection, composer clearing, voice buttons, and
// attaching a local file to a bot chat.
package grokcdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const Endpoint = "http://127.0.0.1:9230"

const startVoiceSelector = `button[aria-label="Start voice chat"],button[aria-label="Start voice input"]`

type Client struct {
	conn        *websocket.Conn
	id          int
	session     string
	Version     string
	Guard       func() error
	mediaLogs   []string
	fileChooser chan int
}

func Open() (*Client, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", Endpoint+"/json/version", nil)
	r, e := http.DefaultClient.Do(req)
	if e != nil {
		return nil, errors.New("CDP unavailable on loopback port 9230")
	}
	defer r.Body.Close()
	var v struct {
		WebSocketDebuggerURL string
		Browser              string
	}
	if e = json.NewDecoder(r.Body).Decode(&v); e != nil {
		return nil, e
	}
	u, e := url.Parse(v.WebSocketDebuggerURL)
	if e != nil || u.Scheme != "ws" || u.Hostname() != "127.0.0.1" || u.Port() != "9230" {
		return nil, errors.New("refusing non-loopback CDP WebSocket")
	}
	w, _, e := websocket.Dial(ctx, u.String(), nil)
	if e != nil {
		return nil, errors.New("CDP websocket unavailable")
	}
	w.SetReadLimit(4 << 20)
	c := &Client{conn: w, Version: v.Browser}
	if b, err := exec.CommandContext(ctx, "dpkg-query", "-W", "-f=${Version}", "grok-bot").Output(); err == nil {
		c.Version = strings.TrimSpace(string(b))
	}
	var targets struct {
		TargetInfos []struct{ TargetID, Type, URL string }
	}
	if e = c.call("Target.getTargets", nil, &targets); e != nil {
		c.Close()
		return nil, e
	}
	for _, t := range targets.TargetInfos {
		if t.Type == "page" && strings.Contains(t.URL, "renderer") {
			var a struct{ SessionID string }
			e = c.call("Target.attachToTarget", map[string]any{"targetId": t.TargetID, "flatten": true}, &a)
			c.session = a.SessionID
			break
		}
	}
	if e != nil || c.session == "" {
		c.Close()
		return nil, errors.New("CDP renderer unavailable")
	}
	return c, nil
}
func (c *Client) Close() { c.conn.CloseNow() }
func (c *Client) call(method string, params any, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	c.id++
	m := map[string]any{"id": c.id, "method": method, "params": params}
	if c.session != "" {
		m["sessionId"] = c.session
	}
	b, _ := json.Marshal(m)
	if e := c.conn.Write(ctx, websocket.MessageText, b); e != nil {
		return errors.New("CDP write failed")
	}
	for {
		_, b, e := c.conn.Read(ctx)
		if e != nil {
			return errors.New("CDP read failed")
		}
		var r struct {
			ID     int
			Method string
			Params json.RawMessage
			Result json.RawMessage
			Error  json.RawMessage
		}
		if e = json.Unmarshal(b, &r); e != nil {
			return e
		}
		if r.ID == 0 && r.Method != "" {
			c.recordMediaLog(r.Method, r.Params)
			c.recordFileChooser(r.Method, r.Params)
			continue
		}
		if r.ID != c.id {
			continue
		}
		if len(r.Error) > 0 {
			return fmt.Errorf("CDP %s failed", method)
		}
		if out != nil {
			return json.Unmarshal(r.Result, out)
		}
		return nil
	}
}

// WatchMediaErrors enables CDP domains that surface renderer exceptions and
// console errors. Only structural, media-related diagnostics are retained.
func (c *Client) WatchMediaErrors() error {
	if e := c.call("Runtime.enable", nil, nil); e != nil {
		return e
	}
	return c.call("Log.enable", nil, nil)
}

func (c *Client) recordMediaLog(method string, params json.RawMessage) {
	if method != "Runtime.exceptionThrown" && method != "Runtime.consoleAPICalled" && method != "Log.entryAdded" {
		return
	}
	s := strings.ToLower(string(params))
	for _, word := range []string{"getusermedia", "media", "microphone", "audio", "capture", "permission", "notallowed", "notfound", "abort", "constraint"} {
		if strings.Contains(s, word) {
			// Do not retain arbitrary console values: they may include page content.
			c.mediaLogs = append(c.mediaLogs, method)
			return
		}
	}
}

func (c *Client) MediaErrors() []string { return append([]string(nil), c.mediaLogs...) }
func (c *Client) Eval(expression string, out any) error {
	var r struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails json.RawMessage
	}
	if e := c.call("Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true, "awaitPromise": true}, &r); e != nil {
		return e
	}
	if len(r.ExceptionDetails) > 0 {
		return errors.New("page evaluation failed")
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Result.Value, out)
}

type Bot struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	ID    string `json:"id"`
}

func BotName(label string) string { return strings.TrimSpace(strings.SplitN(label, ",", 2)[0]) }
func Match(bots []Bot, query string) (Bot, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return Bot{}, errors.New("bot name is required")
	}
	for _, b := range bots {
		if b.ID != "" && strings.EqualFold(b.ID, query) {
			return b, nil
		}
	}
	var matches []Bot
	for _, b := range bots {
		if strings.HasPrefix(strings.ToLower(b.Name), strings.ToLower(query)) {
			matches = append(matches, b)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	var names []string
	for _, b := range bots {
		names = append(names, b.Name)
	}
	return Bot{}, fmt.Errorf("bot %q has %d matches; candidates: %s", query, len(matches), strings.Join(names, ", "))
}

type Snapshot struct {
	Live           bool   `json:"live"`
	Start          bool   `json:"start_button"`
	Composer       bool   `json:"composer_present"`
	ComposerLength int    `json:"composer_length"`
	SelectedBot    string `json:"selected_bot"`
	Bots           []Bot  `json:"bots"`
}

func (c *Client) Snapshot() (Snapshot, error) {
	var s Snapshot
	e := c.Eval(`(()=>{const visible=e=>!!e&&!!e.getClientRects().length; const bots=[...document.querySelectorAll('button[data-agent-id][aria-label]')].map(e=>({name:e.getAttribute('aria-label').split(',')[0].trim(),label:e.getAttribute('aria-label'),id:e.getAttribute('data-agent-id')}));const editors=[...document.querySelectorAll('textarea, [contenteditable="true"]')].filter(visible);const editor=editors.at(-1); const selected=document.querySelector('button[data-agent-id][aria-current="page"],button[data-agent-id][aria-pressed="true"],button[data-agent-id][data-state="active"]');return {live:visible(document.querySelector('button[aria-label="Hang up"]')),start_button:visible(document.querySelector('`+startVoiceSelector+`')),composer_present:!!editor,composer_length:editor?(editor.value??editor.textContent??'').length:0,selected_bot:selected?.getAttribute('aria-label')?.split(',')[0]??document.querySelector('h1')?.textContent?.trim()??'',bots}})()`, &s)
	return s, e
}
func (c *Client) click(selector string) error {
	if c.Guard != nil {
		if e := c.Guard(); e != nil {
			return e
		}
	}
	q, _ := json.Marshal(selector)
	var p struct {
		X, Y  float64
		Found bool
	}
	if e := c.Eval(`(()=>{const e=document.querySelector(`+string(q)+`);if(!e||e.disabled)return {found:false};e.scrollIntoView({block:'nearest'});const r=e.getBoundingClientRect();return {found:!!(r.width&&r.height),x:r.x+r.width/2,y:r.y+r.height/2}})()`, &p); e != nil {
		return e
	}
	if !p.Found {
		return errors.New("required control unavailable")
	}
	for _, t := range []string{"mousePressed", "mouseReleased"} {
		if e := c.call("Input.dispatchMouseEvent", map[string]any{"type": t, "x": p.X, "y": p.Y, "button": "left", "clickCount": 1}, nil); e != nil {
			return e
		}
	}
	return nil
}
func (c *Client) Select(b Bot) error {
	if c.Guard != nil {
		if e := c.Guard(); e != nil {
			return e
		}
	}
	id, _ := json.Marshal(b.ID)
	var found bool
	e := c.Eval(`(()=>{const e=[...document.querySelectorAll('button[data-agent-id]')].find(e=>e.getAttribute('data-agent-id')===`+string(id)+`);if(!e||e.disabled||!e.getClientRects().length)return false;e.click();return true})()`, &found)
	if e != nil {
		return e
	}
	if !found {
		return errors.New("bot control unavailable")
	}
	return nil
}
func (c *Client) Start() error  { return c.click(startVoiceSelector) }
func (c *Client) Hangup() error { return c.click(`button[aria-label="Hang up"]`) }

func (c *Client) evalObject(expression string) (string, error) {
	var r struct {
		Result           struct{ ObjectID string }
		ExceptionDetails json.RawMessage
	}
	if e := c.call("Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": false, "awaitPromise": true}, &r); e != nil {
		return "", e
	}
	if len(r.ExceptionDetails) > 0 {
		return "", errors.New("page evaluation failed")
	}
	return r.Result.ObjectID, nil
}

func (c *Client) recordFileChooser(method string, params json.RawMessage) {
	if method != "Page.fileChooserOpened" || c.fileChooser == nil {
		return
	}
	var p struct {
		BackendNodeID int `json:"backendNodeId"`
	}
	if json.Unmarshal(params, &p) != nil || p.BackendNodeID == 0 {
		return
	}
	select {
	case c.fileChooser <- p.BackendNodeID:
	default:
	}
}
func (c *Client) Clear() error {
	if c.Guard != nil {
		if e := c.Guard(); e != nil {
			return e
		}
	}
	// Native setters trigger React's input handler without Enter or Send.
	return c.Eval(`(()=>{for(const e of [...document.querySelectorAll('textarea,[contenteditable="true"]')].filter(e=>e.getClientRects().length).slice(-1)){if(e.tagName==='TEXTAREA'){Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set.call(e,'')}else{e.textContent=''}e.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'deleteContentBackward',data:null}))}return true})()`, nil)
}
