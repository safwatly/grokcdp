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

## Commands

- `grokcdp launch`: start with CDP at **127.0.0.1:9230** when absent. If the
  app already runs without CDP, report the condition without restarting it.
  A fresh hub health check must confirm call and Talk idle before launch.
- `grokcdp bots [--json]`: sidebar bot names/labels/IDs.
- `grokcdp select <bot>`: unique case-insensitive prefix; requires live off,
  clears the old and selected composers. No message is submitted.
- `grokcdp live on|off`: on clears the composer, clicks Start voice chat and
  waits up to 15 seconds for Hang up. Off clicks Hang up and verifies it gone,
  then clears the composer. This verifies UI state only.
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

Output is JSON for all commands; `--json` is accepted for scripts. Exit codes:
0 success; 1 unexpected failure; 2 usage or unknown/ambiguous bot;
3 CDP/launch unavailable; 4 mutation lock busy; 5 UI/live operation failed;
6 routing failed; 7 health is unsafe or unknown.

`voice` takes both the Patchbay switch lock and the shared Grok UI lock,
records results in `~/.local/state/patchbay/switches.jsonl`, and preserves the
existing `PATCHBAY_REQUIRE_IDLE` and `PATCHBAY_NO_ALERT` aliases (the preferred
idle variable is `GROKCDP_REQUIRE_IDLE=1`). With either idle variable set it
checks hub health immediately before every UI mutation. It never sends text.

Never sends chat messages, presses Enter, clicks Send, places or answers calls.
Set `GROKCDP_REQUIRE_IDLE=1` for live tests: rechecks hub health immediately
before every UI mutation. Normal UI operations may be orchestrated during an
existing call. Do not run standalone live tests while any call/Talk is active.

Launch uses DISPLAY=:0, XAUTHORITY=~/.Xauthority, XDG_RUNTIME_DIR=/run/user/1000,
and DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus, with a detached
session and log at ~/.local/state/grokcdp/app.log. It sets no audio defaults.

## Package

`Open`, `Snapshot`/`Status`, `SelectBot`, `Live`, `Selftest` and `Close` provide
the driver. Acquire `Lock` for mutations; the lock is shared with Patchbay.
Clients are sequential, not safe for concurrent requests. `Client.Guard` lets
an orchestrator enforce safety immediately before every UI mutation.
`Launch(restart, idleCallback)` supports guarded one-time CDP recovery for
Patchbay; refuses to kill an app with working CDP and records its restart budget
in ~/.local/state/grokcdp/restart-used. The CLI never requests restart.

## Configuration

- `GROKCDP_HEALTH_URL`: hub health endpoint checked before guarded live actions. Defaults to `http://127.0.0.1:8787/health`.
- `XAUTHORITY`: X authority file used when launching the app. Defaults to `~/.Xauthority` for the current user.
