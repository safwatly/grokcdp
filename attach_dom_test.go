package grokcdp

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestComposerViewExprReadsSplitChip(t *testing.T) {
	view := evalComposerDOM(t, composerViewExpr, splitChipDOM())
	if view.AttachmentCount != 1 {
		t.Fatalf("attachment_count = %d", view.AttachmentCount)
	}
	if len(view.Attachments) != 1 {
		t.Fatalf("attachments = %#v", view.Attachments)
	}
	chip := view.Attachments[0]
	if chip.AriaLabel != "recording.opus" {
		t.Fatalf("aria-label = %q", chip.AriaLabel)
	}
	if chip.InnerText != "recording\n.opus\n\n8.9kB" {
		t.Fatalf("innerText = %q", chip.InnerText)
	}
	if chip.TextContent != "recording.opus8.9kB" {
		t.Fatalf("textContent = %q", chip.TextContent)
	}
	names := chipNames(view.Attachments)
	if len(names) != 1 || names[0] != "recording.opus" {
		t.Fatalf("chip names = %#v", names)
	}
	view.AttachmentNames = names
	if !attachmentReady(view, "recording.opus") {
		t.Fatal("split composer chip was not recognized")
	}
}

func TestRestoreAttachmentsExprRemovesOnlyStagedChip(t *testing.T) {
	keep, err := json.Marshal([]string{"keep.wav"})
	if err != nil {
		t.Fatal(err)
	}
	expr := strings.Replace(restoreAttachmentsExpr, "KEEP_NAMES", string(keep), 1)
	script := splitChipDOM() + `
installChip({aria:'keep.wav', inner:'keep\\n.wav\\n\\n1.2kB', text:'keep.wav1.2kB'});
` + expr + `
;console.log(JSON.stringify(remainingChips()))
`
	out := runNode(t, script)
	var names []string
	if err := json.Unmarshal([]byte(out), &names); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	if len(names) != 1 || names[0] != "keep.wav" {
		t.Fatalf("remaining chips = %#v", names)
	}
}

func evalComposerDOM(t *testing.T, expr, setup string) composerView {
	t.Helper()
	out := runNode(t, setup+"\nconsole.log(JSON.stringify("+expr+"))\n")
	var view composerView
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	return view
}

func runNode(t *testing.T, script string) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required to evaluate composer DOM expressions")
	}
	path := filepath.Join(t.TempDir(), "composer.js")
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func splitChipDOM() string {
	return `
const nodes = [];
function matches(el, selector) {
  return selector.split(',').some(part => matchOne(el, part.trim()));
}
function matchOne(el, sel) {
  if (!sel) return false;
  if (sel.includes(' ')) {
    const [parentSel, childSel] = sel.split(/\s+/);
    return el.parent && matches(el.parent, parentSel) && matchOne(el, childSel);
  }
  if (sel.startsWith('.')) return el.className.split(/\s+/).includes(sel.slice(1));
  const attr = sel.match(/^([a-z0-9-]*)\[([^=\]]+)(?:=\"([^\"]*)\")?\]$/i);
  if (attr) {
    const [, tag, key, value] = attr;
    if (tag && el.tagName !== tag.toUpperCase()) return false;
    const got = el.getAttribute(key);
    return value === undefined ? got !== null : got === value;
  }
  if (sel.startsWith('[') ) {
    const m = sel.match(/^\[([^=\]]+)(?:=\"([^\"]*)\")?\]$/);
    if (!m) return false;
    const got = el.getAttribute(m[1]);
    return m[2] === undefined ? got !== null : got === m[2];
  }
  return el.tagName === sel.toUpperCase();
}
function makeEl(opts) {
  const el = {
    tagName: (opts.tag || 'div').toUpperCase(),
    className: opts.className || '',
    innerText: opts.innerText || '',
    textContent: opts.textContent || opts.innerText || '',
    value: opts.value,
    disabled: !!opts.disabled,
    parent: opts.parent || null,
    children: [],
    attrs: Object.assign({}, opts.attrs || {}),
    getAttribute(name) { return Object.prototype.hasOwnProperty.call(this.attrs, name) ? this.attrs[name] : null; },
    getClientRects() { return opts.hidden ? [] : [{width: 10, height: 10}]; },
    querySelectorAll(selector) { return this.children.filter(child => matches(child, selector) || child.querySelectorAll(selector).length).flatMap(child => matches(child, selector) ? [child, ...child.querySelectorAll(selector)] : child.querySelectorAll(selector)); },
    click() {
      const chip = this.parent && String(this.parent.className).split(/\s+/).includes('sand-prompt-attachment') ? this.parent : this;
      chip.removed = true;
      if (chip.parent) chip.parent.children = chip.parent.children.filter(child => child !== chip);
    }
  };
  nodes.push(el);
  if (el.parent) el.parent.children.push(el);
  return el;
}
global.document = {
  querySelectorAll(selector) { return nodes.filter(el => !el.removed && matches(el, selector)); },
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
};
const attachments = makeEl({className: 'sand-prompt-attachments', attrs: {role: 'list', 'aria-label': 'Attachments'}});
function installChip({aria, inner, text}) {
  const chip = makeEl({className: 'sand-prompt-attachment', parent: attachments, innerText: inner, textContent: text, attrs: {role: 'listitem', 'aria-label': aria}});
  makeEl({tag: 'span', parent: chip, innerText: aria.replace(/\.[^.]+$/, ''), textContent: aria.replace(/\.[^.]+$/, '')});
  makeEl({tag: 'span', parent: chip, innerText: aria.slice(aria.lastIndexOf('.')), textContent: aria.slice(aria.lastIndexOf('.'))});
  makeEl({tag: 'button', parent: chip, attrs: {'aria-label': 'Remove ' + aria}});
  return chip;
}
makeEl({tag: 'input', className: 'sand-prompt-file-input', attrs: {type: 'file', multiple: ''}});
makeEl({tag: 'button', className: 'sand-prompt-attach', attrs: {'aria-label': 'Composer actions', 'aria-haspopup': 'menu'}});
makeEl({tag: 'button', attrs: {'aria-label': 'Send message'}});
makeEl({className: 'tiptap ProseMirror sand-prompt-field', attrs: {'aria-label': 'Prompt', contenteditable: 'true', role: 'textbox'}, textContent: ''});
installChip({aria: 'recording.opus', inner: 'recording\n.opus\n\n8.9kB', text: 'recording.opus8.9kB'});
function remainingChips() {
  return nodes.filter(el => !el.removed && el.className.split(/\s+/).includes('sand-prompt-attachment')).map(el => el.getAttribute('aria-label'));
}
`
}
