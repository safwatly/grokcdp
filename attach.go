package grokcdp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxAttachBytes = 25 << 20

var (
	attachReadyTimeout = 15 * time.Second
	sendReadyTimeout   = 8 * time.Second
	sendDoneTimeout    = 10 * time.Second
	attachPoll         = 100 * time.Millisecond
)

// AttachRequest is a local file destined for one bot chat.
type AttachRequest struct {
	Bot    string
	Path   string
	Text   string
	DryRun bool
}

// AttachResult reports whether the file was staged and submitted.
type AttachResult struct {
	OK       bool   `json:"ok"`
	Bot      string `json:"bot"`
	BotID    string `json:"bot_id"`
	File     string `json:"file"`
	FileName string `json:"file_name"`
	Bytes    int64  `json:"bytes"`
	Text     string `json:"text,omitempty"`
	Attached bool   `json:"attached"`
	Sent     bool   `json:"sent"`
	DryRun   bool   `json:"dry_run"`
	Error    string `json:"error,omitempty"`
}

type composerView struct {
	FileInput         bool     `json:"file_input"`
	FileInputDisabled bool     `json:"file_input_disabled"`
	AttachButton      bool     `json:"attach_button"`
	AttachDisabled    bool     `json:"attach_disabled"`
	SendButton        bool     `json:"send_button"`
	SendDisabled      bool     `json:"send_disabled"`
	AttachmentCount   int      `json:"attachment_count"`
	AttachmentNames   []string `json:"attachment_names"`
	ComposerText      string   `json:"composer_text"`
	Live              bool     `json:"live"`
	ErrorText         string   `json:"error_text"`
}

type attachUI interface {
	snap() (Snapshot, error)
	selectNamed(string) error
	clearComposer() error
	view() (composerView, error)
	putFile(string) error
	insertText(string) error
	pressSend() error
	checkGuard() error
}

type clientAttach struct{ c *Client }

func (a clientAttach) snap() (Snapshot, error)      { return a.c.Snapshot() }
func (a clientAttach) selectNamed(q string) error   { return a.c.SelectBot(q) }
func (a clientAttach) clearComposer() error         { return a.c.clearAttachComposer() }
func (a clientAttach) view() (composerView, error)  { return a.c.composerView() }
func (a clientAttach) putFile(path string) error    { return a.c.putComposerFile(path) }
func (a clientAttach) insertText(text string) error { return a.c.insertComposerText(text) }
func (a clientAttach) pressSend() error             { return a.c.pressSend() }
func (a clientAttach) checkGuard() error {
	if a.c.Guard != nil {
		return a.c.Guard()
	}
	return nil
}

// ResolveAttachFile checks that path is a readable regular file within the
// app's typical per-file size limit and returns its absolute path and size.
func ResolveAttachFile(path string) (string, int64, error) {
	if strings.TrimSpace(path) == "" {
		return "", 0, errors.New("file path is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", 0, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", 0, fmt.Errorf("file unavailable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", 0, errors.New("path is not a regular file")
	}
	if info.Size() <= 0 {
		return "", 0, errors.New("file is empty")
	}
	if info.Size() > maxAttachBytes {
		return "", 0, fmt.Errorf("file is %d bytes; attachments are limited to %d bytes", info.Size(), maxAttachBytes)
	}
	f, err := os.Open(abs)
	if err != nil {
		return "", 0, fmt.Errorf("file unreadable: %w", err)
	}
	f.Close()
	return abs, info.Size(), nil
}

// Attach selects the bot, stages the local file on the chat composer, types
// any caption, and submits unless DryRun is set.
func (c *Client) Attach(req AttachRequest) (AttachResult, error) {
	return runAttach(clientAttach{c}, req)
}

func runAttach(ui attachUI, req AttachRequest) (AttachResult, error) {
	abs, size, err := ResolveAttachFile(req.Path)
	if err != nil {
		return AttachResult{}, err
	}
	out := AttachResult{File: abs, FileName: filepath.Base(abs), Bytes: size, Text: req.Text, DryRun: req.DryRun}
	s, err := ui.snap()
	if err != nil {
		return out, err
	}
	bot, err := Match(s.Bots, req.Bot)
	if err != nil {
		return out, err
	}
	out.Bot, out.BotID = bot.Name, bot.ID
	if s.Live {
		return out, errors.New("turn live off before attaching a file")
	}
	if err = ui.checkGuard(); err != nil {
		return out, err
	}
	if err = ui.selectNamed(bot.Name); err != nil {
		return out, err
	}
	if err = ui.clearComposer(); err != nil {
		return out, err
	}
	view, err := ui.view()
	if err != nil {
		return out, err
	}
	if view.Live {
		return out, errors.New("turn live off before attaching a file")
	}
	if !view.FileInput && !view.AttachButton {
		return out, errors.New("composer file input and attach button unavailable")
	}
	if view.FileInput && view.FileInputDisabled && (!view.AttachButton || view.AttachDisabled) {
		return out, errors.New("composer file input is disabled")
	}
	if !view.FileInput && view.AttachDisabled {
		return out, errors.New("attach button is disabled")
	}
	if err = ui.checkGuard(); err != nil {
		return out, err
	}
	if err = ui.putFile(abs); err != nil {
		return out, err
	}
	view, err = waitComposer(ui, attachReadyTimeout, func(v composerView) bool {
		return attachmentReady(v, out.FileName)
	})
	if err != nil {
		return out, err
	}
	if view.ErrorText != "" && !attachmentReady(view, out.FileName) {
		return out, fmt.Errorf("attachment refused: %s", view.ErrorText)
	}
	if !attachmentReady(view, out.FileName) {
		if view.ErrorText != "" {
			return out, fmt.Errorf("attachment was not accepted: %s", view.ErrorText)
		}
		return out, errors.New("attachment was not accepted by the composer")
	}
	out.Attached = true
	if strings.TrimSpace(req.Text) != "" {
		if err = ui.checkGuard(); err != nil {
			return out, err
		}
		if err = ui.insertText(req.Text); err != nil {
			return out, err
		}
		view, err = waitComposer(ui, sendReadyTimeout, func(v composerView) bool {
			return strings.Contains(v.ComposerText, strings.TrimSpace(req.Text))
		})
		if err != nil {
			return out, err
		}
		if !strings.Contains(view.ComposerText, strings.TrimSpace(req.Text)) {
			return out, errors.New("caption did not appear in the composer")
		}
	}
	view, err = waitComposer(ui, sendReadyTimeout, func(v composerView) bool {
		return v.SendButton && !v.SendDisabled
	})
	if err != nil {
		return out, err
	}
	if !view.SendButton {
		return out, errors.New("send button unavailable")
	}
	if view.SendDisabled {
		return out, errors.New("send button is disabled")
	}
	if req.DryRun {
		out.OK = true
		return out, nil
	}
	if err = ui.checkGuard(); err != nil {
		return out, err
	}
	if err = ui.pressSend(); err != nil {
		return out, err
	}
	view, err = waitComposer(ui, sendDoneTimeout, func(v composerView) bool {
		return v.AttachmentCount == 0 && strings.TrimSpace(v.ComposerText) == ""
	})
	if err != nil {
		return out, err
	}
	if view.AttachmentCount != 0 || strings.TrimSpace(view.ComposerText) != "" {
		return out, errors.New("message was not submitted")
	}
	out.Sent = true
	out.OK = true
	return out, nil
}

func attachmentReady(v composerView, name string) bool {
	if v.AttachmentCount == 0 {
		return false
	}
	if name == "" {
		return true
	}
	for _, n := range v.AttachmentNames {
		if strings.Contains(strings.ToLower(n), strings.ToLower(name)) {
			return true
		}
	}
	return v.AttachmentCount > 0 && len(v.AttachmentNames) == 0
}

func waitComposer(ui attachUI, timeout time.Duration, ready func(composerView) bool) (composerView, error) {
	deadline := time.Now().Add(timeout)
	var last composerView
	var err error
	for time.Now().Before(deadline) {
		last, err = ui.view()
		if err != nil {
			return last, err
		}
		if last.ErrorText != "" && last.AttachmentCount == 0 {
			return last, fmt.Errorf("attachment refused: %s", last.ErrorText)
		}
		if ready(last) {
			return last, nil
		}
		time.Sleep(attachPoll)
	}
	return last, nil
}

func (c *Client) composerView() (composerView, error) {
	var v composerView
	err := c.Eval(composerViewExpr, &v)
	return v, err
}

func (c *Client) clearAttachComposer() error {
	if err := c.Clear(); err != nil {
		return err
	}
	if c.Guard != nil {
		if err := c.Guard(); err != nil {
			return err
		}
	}
	return c.Eval(clearAttachmentsExpr, nil)
}

func (c *Client) putComposerFile(path string) error {
	if c.Guard != nil {
		if err := c.Guard(); err != nil {
			return err
		}
	}
	if err := c.call("DOM.enable", nil, nil); err != nil {
		return err
	}
	view, err := c.composerView()
	if err != nil {
		return err
	}
	if view.FileInput && !view.FileInputDisabled {
		return c.setFileOnInput(path)
	}
	return c.setFileViaChooser(path)
}

func (c *Client) setFileOnInput(path string) error {
	id, err := c.evalObject(fileInputExpr)
	if err != nil {
		return err
	}
	if id == "" {
		return errors.New("composer file input unavailable")
	}
	if err := c.call("DOM.setFileInputFiles", map[string]any{"objectId": id, "files": []string{path}}, nil); err != nil {
		return errors.New("composer file input rejected the file")
	}
	return nil
}

func (c *Client) setFileViaChooser(path string) error {
	if err := c.call("Page.enable", nil, nil); err != nil {
		return err
	}
	if err := c.call("Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}, nil); err != nil {
		return err
	}
	defer c.call("Page.setInterceptFileChooserDialog", map[string]any{"enabled": false}, nil)
	c.fileChooser = make(chan int, 1)
	defer func() { c.fileChooser = nil }()
	view, err := c.composerView()
	if err != nil {
		return err
	}
	if !view.AttachButton {
		return errors.New("attach button unavailable")
	}
	if view.AttachDisabled {
		return errors.New("attach button is disabled")
	}
	if err := c.clickAttach(); err != nil {
		return err
	}
	_ = c.Eval(clickAttachMenuExpr, nil)
	var node int
	select {
	case node = <-c.fileChooser:
	case <-time.After(4 * time.Second):
		if err := c.setFileOnInput(path); err == nil {
			return nil
		}
		return errors.New("file chooser did not open")
	}
	if err := c.call("DOM.setFileInputFiles", map[string]any{"backendNodeId": node, "files": []string{path}}, nil); err != nil {
		return errors.New("file chooser rejected the file")
	}
	return nil
}

func (c *Client) clickAttach() error {
	if err := c.click(`.sand-prompt-attach`); err == nil {
		return nil
	}
	if err := c.click(`button[aria-label="Attach file"]`); err == nil {
		return nil
	}
	if err := c.click(`button[aria-label="Composer actions"]`); err == nil {
		return nil
	}
	return c.click(`.sand-prompt-actions-row button`)
}

func (c *Client) insertComposerText(text string) error {
	if c.Guard != nil {
		if err := c.Guard(); err != nil {
			return err
		}
	}
	q, err := json.Marshal(text)
	if err != nil {
		return err
	}
	var ok bool
	if err := c.Eval(`(()=>{const ed=document.querySelector('.ProseMirror.sand-prompt-field,[contenteditable="true"][role="textbox"][aria-label="Prompt"],textarea,[contenteditable="true"]');if(!ed)return false;ed.focus();const text=`+string(q)+`;const lines=text.split(/\r?\n/);if(ed.tagName==='TEXTAREA'){const set=Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set;set.call(ed,text);ed.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertText',data:text}))}else{lines.forEach((line,i)=>{if(i>0)document.execCommand('insertParagraph');if(line)document.execCommand('insertText',false,line)})}return true})()`, &ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("composer unavailable")
	}
	return nil
}

func (c *Client) pressSend() error {
	if err := c.click(`button[aria-label="Send message"]`); err == nil {
		return nil
	}
	if err := c.click(`button.sand-prompt-send`); err == nil {
		return nil
	}
	if err := c.click(`.sand-prompt-send button`); err == nil {
		return nil
	}
	return errors.New("send button unavailable")
}

const fileInputExpr = `(()=>{const inputs=[...document.querySelectorAll('input.sand-prompt-file-input,input[type=file]')];return inputs.find(e=>!e.disabled)||inputs[0]||null})()`

const clickAttachMenuExpr = `(()=>{const item=[...document.querySelectorAll('button,[role="menuitem"],[role="option"]')].find(e=>{const t=(e.innerText||e.getAttribute('aria-label')||'').trim().toLowerCase();return t==='attach files'||t==='attach file'||t==='add attachment'});if(!item)return false;item.click();return true})()`

const clearAttachmentsExpr = `(()=>{for(const b of document.querySelectorAll('.sand-prompt-attachment button,.sand-prompt-attachments button')){if(b.getClientRects().length)b.click()}return true})()`

const composerViewExpr = `(()=>{
const visible=e=>!!e&&!!e.getClientRects().length;
const disabled=e=>!e||!!e.disabled||e.getAttribute('aria-disabled')==='true';
const file=[...document.querySelectorAll('input.sand-prompt-file-input,input[type=file]')];
const attach=document.querySelector('.sand-prompt-attach,button[aria-label="Attach file"],button[aria-label="Composer actions"],.sand-prompt-actions-row button');
const send=[...document.querySelectorAll('button[aria-label="Send message"],button.sand-prompt-send,.sand-prompt-send button,.sand-prompt-send')].find(visible);
const chips=[...document.querySelectorAll('.sand-prompt-attachment,.sand-prompt-attachments [role="listitem"],.sand-prompt-attachments > *')].filter(visible);
const names=chips.map(e=>(e.innerText||e.getAttribute('aria-label')||'').trim()).filter(Boolean);
const ed=document.querySelector('.ProseMirror.sand-prompt-field,[contenteditable="true"][role="textbox"][aria-label="Prompt"]')||[...document.querySelectorAll('textarea,[contenteditable="true"]')].filter(visible).at(-1);
const err=[...document.querySelectorAll('[role="alert"],[role="status"]')].map(e=>(e.innerText||'').trim()).find(t=>/too large|refused|couldn.t attach|failed to attach|limit/i.test(t))||'';
return {file_input:file.length>0,file_input_disabled:file.length>0&&file.every(disabled),attach_button:visible(attach),attach_disabled:disabled(attach),send_button:!!send,send_disabled:disabled(send),attachment_count:chips.length,attachment_names:names,composer_text:ed?(ed.value??ed.textContent??''):'',live:visible(document.querySelector('button[aria-label="Hang up"]')),error_text:err};
})()`
