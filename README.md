# grokcdp

A Go package and CLI for the Grok Bot Electron UI and its live-voice
orchestration. Audio devices, routing, rooms, meters, cues and watchdog policy
belong to the separate `../patchbay` repository.

History was preserved with `git subtree split --prefix=internal/cdp` from
Patchbay through commit `181002e`; original CDP changes include `49b209f` and
`ae540b8`. The extracted history precedes the module/CLI commit.

## Build

Requires Go 1.27.2 or newer and the local Grok Bot app.

```sh
go test ./...
go build -o ~/bin/grokcdp ./cmd/grokcdp
```

Attach a local audio clip to a bot chat:

```sh
grokcdp attach 'Bot name' ./clip.opus --text 'Voicemail clip' --json
grokcdp attach bot-id ./clip.opus --dry-run --json
```

## Commands

- `grokcdp launch`: start with CDP at **127.0.0.1:9230** when absent. If the
  app already runs without CDP, report the condition without restarting it.
  A fresh hub health check must confirm call and Talk idle before launch.
- `grokcdp bots [--json]`: sidebar bot names/labels/IDs.
- `grokcdp select <bot>`: unique case-insensitive prefix; requires live off,
  clears the old and selected composers. No message is submitted.
- `grokcdp live on|off`: on clears the composer, clicks Start voice chat or
  Start voice input, and waits up to 15 seconds for Hang up. Off clicks Hang
  up and verifies it gone, then clears the composer. This verifies UI state only.
- `grokcdp status [--json]`: cdp_up, app_version, selected_bot, live,
  composer_length and bots. No audio or phone state.
- `grokcdp probe`: read-only CDP report of visible audio-input devices and
  microphone permission; it never calls `getUserMedia`.
- `grokcdp selftest`: non-invasive selector and loopback listener checks.
- `grokcdp voice <bot> [--json]`: unique case-insensitive prefix; safely ends
  any existing live session, selects the bot, starts live voice, then executes
  `~/bin/patchbay route grok on`. It retries up to three times.
- `grokcdp voice off`: ends live voice, clears the composer, then executes
  `~/bin/patchbay route grok off`.
- `grokcdp voice status`: Grok UI voice state (without changing routing).
- `grokcdp attach <bot> <file> [--text <message>] [--dry-run|--no-send]`:
  unique case-insensitive name prefix or exact bot ID. Selects the bot,
  stages a local file on the chat composer (audio such as `.opus`, `.ogg`,
  `.mp3`, `.m4a`, `.wav` is supported), optionally types a caption, then
  clicks Send. `--dry-run` and `--no-send` stage the file and caption,
  confirm the composer accepted them, then remove the attachment they
  staged without submitting. A failed attach also removes the chip it
  staged. Attachments that were already in the composer stay in place.
  Live voice must be off. Files must be readable, non-empty, and at most
  25 MiB.

Output is JSON for all commands; `--json` is accepted for scripts. Exit codes:
0 success; 1 unexpected failure; 2 usage, unknown/ambiguous bot, or bad file;
3 CDP/launch unavailable; 4 mutation lock busy; 5 UI/live/attach operation failed;
6 routing failed; 7 health is unsafe or unknown.

`voice` takes both the Patchbay switch lock and the shared Grok UI lock,
records results in `~/.local/state/patchbay/switches.jsonl`, and preserves the
existing `PATCHBAY_REQUIRE_IDLE` and `PATCHBAY_NO_ALERT` aliases (the preferred
idle variable is `GROKCDP_REQUIRE_IDLE=1`). With either idle variable set it
checks hub health immediately before every UI mutation. It never sends text.

`attach` is the only command that submits a chat message. Other commands never
send chat messages, press Enter, click Send, place or answer calls.
Set `GROKCDP_REQUIRE_IDLE=1` for live tests: rechecks hub health immediately
before every UI mutation. Normal UI operations may be orchestrated during an
existing call. Do not run standalone live tests while any call/Talk is active.

Launch uses DISPLAY=:0, XAUTHORITY=~/.Xauthority, XDG_RUNTIME_DIR=/run/user/1000,
and DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus, with a detached
session and log at ~/.local/state/grokcdp/app.log. It sets no audio defaults.

## Export a bot

The desktop exporter is a separate Python command. It uses the signed-in Grok
Bot renderer and reads the matching transcript replica from the app profile.
Launch the intended profile with CDP bound to `127.0.0.1`. For the default
profile, `grokcdp launch` starts CDP on port `9230` when the app can launch.

```sh
python3 -m venv .venv
.venv/bin/python -m pip install -r cmd/grokcdp-export/requirements.txt
.venv/bin/python cmd/grokcdp-export/main.py 'Bot name' \
  --port 9230 \
  --profile "${XDG_CONFIG_HOME:-$HOME/.config}/Grok Bot" \
  --output "$HOME/grok-exports/default"
```

Use Python 3.9 or newer. You can pass an exact bot name or ID. For a secondary
profile, supply its CDP port, user data directory, and a separate archive root.
The command checks that the transcript replica belongs to the account signed
in on the chosen port. Run one exporter per app instance at a time because it
uses the current conversation view.

To discover bot IDs programmatically, pass `--list` without a bot name or
output directory. The JSON combines the current sidebar with the signed-in
account's cached roster, including bots in collapsed sections. It indicates
whether each bot is in the sidebar and whether it has a local transcript
replica. Expand the bot's sidebar section if needed, then pass its `id` as the
bot argument to export it.

Each bot folder contains the scrolled conversation, structured local transcript,
About text, visible routine details, and the library inventory and downloaded
files. Chat attachments found in the replica are linked at their sequence
positions. The exporter uses the app's original file reads, so it does not open
a save dialog. Routine credentials are omitted.

See `export-status.json` for transcript coverage and file failures. The scrolled
capture covers what the UI loaded and the replica can be a limited tail. Files
older than the replica that lack an attachment record may only appear in the
library. Library types without a supported file read are reported as incomplete.

## Package

`Open`, `Snapshot`/`Status`, `SelectBot`, `Live`, `Attach`, `Selftest` and `Close` provide
the driver. Acquire `Lock` for mutations; the lock is shared with Patchbay.
Clients are sequential, not safe for concurrent requests. `Client.Guard` lets
an orchestrator enforce safety immediately before every UI mutation.
`Launch(restart, idleCallback)` supports guarded one-time CDP recovery for
Patchbay; refuses to kill an app with working CDP and records its restart budget
in ~/.local/state/grokcdp/restart-used. The CLI never requests restart.

## Configuration

- `GROKCDP_HEALTH_URL`: hub health endpoint checked before guarded live actions. Defaults to `http://127.0.0.1:8787/health`.
- `XAUTHORITY`: X authority file used when launching the app. Defaults to `~/.Xauthority` for the current user.
