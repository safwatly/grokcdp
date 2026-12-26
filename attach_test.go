package grokcdp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeAttach struct {
	bots       []Bot
	live       bool
	viewState  composerView
	selected   string
	file       string
	typed      string
	sent       bool
	cleared    int
	unstaged   int
	guardErr   error
	putErr     error
	sendErr    error
	acceptFile bool
	acceptSend bool
	captionOK  bool
	splitChip  bool
}

func (f *fakeAttach) snap() (Snapshot, error) {
	return Snapshot{Live: f.live, Bots: f.bots, SelectedBot: f.selected, Composer: true}, nil
}
func (f *fakeAttach) selectNamed(q string) error {
	b, err := Match(f.bots, q)
	if err != nil {
		return err
	}
	f.selected = b.Name
	return nil
}
func (f *fakeAttach) clearComposer() error {
	f.cleared++
	f.viewState.ComposerText = ""
	return nil
}
func (f *fakeAttach) view() (composerView, error) {
	v := f.viewState
	v.AttachmentNames = append([]string(nil), f.viewState.AttachmentNames...)
	v.Attachments = append([]composerChip(nil), f.viewState.Attachments...)
	return v, nil
}
func (f *fakeAttach) putFile(path string) error {
	if f.putErr != nil {
		return f.putErr
	}
	f.file = path
	if f.acceptFile {
		base := filepath.Base(path)
		chip := composerChip{AriaLabel: base, InnerText: base, TextContent: base}
		if f.splitChip {
			ext := filepath.Ext(base)
			stem := strings.TrimSuffix(base, ext)
			chip.InnerText = stem + "\n" + ext + "\n\n8.9kB"
			chip.TextContent = base + "8.9kB"
		}
		f.viewState.Attachments = append(f.viewState.Attachments, chip)
		f.viewState.AttachmentNames = chipNames(f.viewState.Attachments)
		f.viewState.AttachmentCount = len(f.viewState.Attachments)
		f.viewState.SendButton = true
		f.viewState.SendDisabled = false
	}
	return nil
}
func (f *fakeAttach) insertText(text string) error {
	f.typed = text
	if f.captionOK {
		f.viewState.ComposerText = text
	}
	return nil
}
func (f *fakeAttach) pressSend() error {
	if f.sendErr != nil {
		return f.sendErr
	}
	f.sent = true
	if f.acceptSend {
		f.viewState.AttachmentCount = 0
		f.viewState.AttachmentNames = nil
		f.viewState.Attachments = nil
		f.viewState.ComposerText = ""
	}
	return nil
}
func (f *fakeAttach) unstage(keep composerView) error {
	f.unstaged++
	f.viewState.Attachments = append([]composerChip(nil), keep.Attachments...)
	f.viewState.AttachmentNames = append([]string(nil), keep.AttachmentNames...)
	f.viewState.AttachmentCount = keep.AttachmentCount
	f.viewState.ComposerText = keep.ComposerText
	return nil
}
func (f *fakeAttach) checkGuard() error { return f.guardErr }

func attachFixture(t *testing.T) (string, *fakeAttach) {
	t.Helper()
	attachReadyTimeout = 40 * time.Millisecond
	sendReadyTimeout = 40 * time.Millisecond
	sendDoneTimeout = 40 * time.Millisecond
	attachPoll = 5 * time.Millisecond
	p := filepath.Join(t.TempDir(), "clip.opus")
	if err := os.WriteFile(p, []byte("opus-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	ui := &fakeAttach{
		bots:       []Bot{{Name: "Alpha", ID: "bot-1"}, {Name: "Alpine", ID: "bot-2"}},
		acceptFile: true,
		acceptSend: true,
		captionOK:  true,
		viewState: composerView{
			FileInput:    true,
			AttachButton: true,
			SendButton:   false,
			SendDisabled: true,
		},
	}
	return p, ui
}

func TestResolveAttachFile(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := ResolveAttachFile(""); err == nil {
		t.Fatal("blank path accepted")
	}
	if _, _, err := ResolveAttachFile(filepath.Join(dir, "missing.wav")); err == nil {
		t.Fatal("missing file accepted")
	}
	if _, _, err := ResolveAttachFile(dir); err == nil {
		t.Fatal("directory accepted")
	}
	empty := filepath.Join(dir, "empty.mp3")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveAttachFile(empty); err == nil {
		t.Fatal("empty file accepted")
	}
	ok := filepath.Join(dir, "clip.m4a")
	if err := os.WriteFile(ok, []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}
	abs, size, err := ResolveAttachFile(ok)
	if err != nil || size != 5 || !filepath.IsAbs(abs) {
		t.Fatalf("%s %d %v", abs, size, err)
	}
}

func TestAttachSendsFileAndCaption(t *testing.T) {
	path, ui := attachFixture(t)
	got, err := runAttach(ui, AttachRequest{Bot: "bot-1", Path: path, Text: "clip caption"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.OK || !got.Attached || !got.Sent || got.Bot != "Alpha" || got.FileName != "clip.opus" || ui.typed != "clip caption" || !ui.sent {
		t.Fatalf("%+v ui=%+v", got, ui)
	}
}

func TestAttachDryRunDoesNotSend(t *testing.T) {
	path, ui := attachFixture(t)
	got, err := runAttach(ui, AttachRequest{Bot: "Al", Path: path, DryRun: true})
	if err == nil {
		t.Fatal("ambiguous bot allowed")
	}
	got, err = runAttach(ui, AttachRequest{Bot: "Alph", Path: path, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !got.OK || !got.Attached || got.Sent || !got.DryRun || ui.sent {
		t.Fatalf("%+v sent=%v", got, ui.sent)
	}
	if ui.viewState.AttachmentCount != 0 || ui.unstaged == 0 {
		t.Fatalf("dry-run left staged chip: %+v unstaged=%d", ui.viewState, ui.unstaged)
	}
}

func TestAttachRecognizesSplitAudioChip(t *testing.T) {
	path, ui := attachFixture(t)
	ui.splitChip = true
	got, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path, Text: "clip caption"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.OK || !got.Attached || !got.Sent || ui.viewState.AttachmentCount != 0 {
		t.Fatalf("%+v ui=%+v", got, ui)
	}
}

func TestAttachmentChipNamePrefersAriaLabel(t *testing.T) {
	chip := composerChip{
		AriaLabel:   "recording.opus",
		InnerText:   "recording\n.opus\n\n8.9kB",
		TextContent: "recording.opus8.9kB",
	}
	if got := attachmentChipName(chip); got != "recording.opus" {
		t.Fatalf("chip name = %q", got)
	}
	view := composerView{AttachmentCount: 1, AttachmentNames: []string{chip.InnerText}}
	if attachmentReady(view, "recording.opus") != true {
		t.Fatal("split innerText chip was not recognized")
	}
	view.AttachmentNames = chipNames([]composerChip{chip})
	if !attachmentReady(view, "recording.opus") {
		t.Fatal("aria-label chip was not recognized")
	}
	if attachmentReady(composerView{AttachmentCount: 1, AttachmentNames: []string{"other.wav"}}, "recording.opus") {
		t.Fatal("unrelated chip matched")
	}
}

func TestAttachDryRunKeepsExistingAttachment(t *testing.T) {
	path, ui := attachFixture(t)
	ui.splitChip = true
	ui.viewState.Attachments = []composerChip{{AriaLabel: "keep.wav", InnerText: "keep\n.wav\n\n1.2kB", TextContent: "keep.wav1.2kB"}}
	ui.viewState.AttachmentNames = chipNames(ui.viewState.Attachments)
	ui.viewState.AttachmentCount = 1
	got, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !got.OK || !got.Attached || got.Sent || ui.sent {
		t.Fatalf("%+v sent=%v", got, ui.sent)
	}
	if ui.viewState.AttachmentCount != 1 || len(ui.viewState.AttachmentNames) != 1 || ui.viewState.AttachmentNames[0] != "keep.wav" {
		t.Fatalf("pre-existing chip lost: %+v", ui.viewState)
	}
}

func TestAttachFailureRemovesStagedChip(t *testing.T) {
	path, ui := attachFixture(t)
	ui.splitChip = true
	ui.captionOK = false
	ui.viewState.Attachments = []composerChip{{AriaLabel: "keep.wav", InnerText: "keep.wav", TextContent: "keep.wav"}}
	ui.viewState.AttachmentNames = []string{"keep.wav"}
	ui.viewState.AttachmentCount = 1
	if _, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path, Text: "hello"}); err == nil || !strings.Contains(err.Error(), "caption") {
		t.Fatalf("caption: %v", err)
	}
	if ui.sent {
		t.Fatal("failed attach sent the message")
	}
	if ui.viewState.AttachmentCount != 1 || ui.viewState.AttachmentNames[0] != "keep.wav" {
		t.Fatalf("cleanup removed the wrong chip: %+v", ui.viewState)
	}
}

func TestAttachFailureModes(t *testing.T) {
	path, ui := attachFixture(t)
	ui.live = true
	if _, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path}); err == nil || !strings.Contains(err.Error(), "live") {
		t.Fatalf("live: %v", err)
	}

	path, ui = attachFixture(t)
	ui.viewState.FileInput = false
	ui.viewState.AttachButton = false
	if _, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path}); err == nil || !strings.Contains(err.Error(), "file input") {
		t.Fatalf("missing controls: %v", err)
	}

	path, ui = attachFixture(t)
	ui.viewState.FileInputDisabled = true
	ui.viewState.AttachDisabled = true
	if _, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled input: %v", err)
	}

	path, ui = attachFixture(t)
	ui.acceptFile = false
	if _, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path}); err == nil || !strings.Contains(err.Error(), "not accepted") {
		t.Fatalf("unaccepted: %v", err)
	}

	path, ui = attachFixture(t)
	ui.captionOK = false
	if _, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path, Text: "hello"}); err == nil || !strings.Contains(err.Error(), "caption") {
		t.Fatalf("caption: %v", err)
	}

	path, ui = attachFixture(t)
	wrapped := &sendHide{fakeAttach: ui, hide: true}
	if _, err := runAttach(wrapped, AttachRequest{Bot: "Alpha", Path: path}); err == nil || !strings.Contains(err.Error(), "send button") {
		t.Fatalf("missing send: %v", err)
	}

	path, ui = attachFixture(t)
	disabled := &sendHide{fakeAttach: ui, disable: true}
	if _, err := runAttach(disabled, AttachRequest{Bot: "Alpha", Path: path}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled send: %v", err)
	}

	path, ui = attachFixture(t)
	ui.acceptSend = false
	if _, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path}); err == nil || !strings.Contains(err.Error(), "not submitted") {
		t.Fatalf("unsent: %v", err)
	}

	path, ui = attachFixture(t)
	ui.guardErr = errors.New("health busy")
	if _, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path}); !errors.Is(err, ui.guardErr) {
		t.Fatalf("guard: %v", err)
	}

	path, ui = attachFixture(t)
	ui.putErr = errors.New("composer file input unavailable")
	if _, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path}); err == nil || !strings.Contains(err.Error(), "file input") {
		t.Fatalf("put: %v", err)
	}
}

type sendHide struct {
	*fakeAttach
	hide    bool
	disable bool
}

func (s *sendHide) putFile(path string) error {
	if err := s.fakeAttach.putFile(path); err != nil {
		return err
	}
	if s.hide {
		s.viewState.SendButton = false
		s.viewState.SendDisabled = true
	}
	if s.disable {
		s.viewState.SendButton = true
		s.viewState.SendDisabled = true
	}
	return nil
}

func TestAttachRefusedByComposer(t *testing.T) {
	path, ui := attachFixture(t)
	ui.acceptFile = false
	ui.viewState.ErrorText = "file too large"
	if _, err := runAttach(ui, AttachRequest{Bot: "Alpha", Path: path}); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("refused: %v", err)
	}
}
