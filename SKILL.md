---
name: grok-voice
description: >-
  Use when asked to switch which Grok Bot is on the live phone call, take it
  yourself, end live voice, or check voice status.
---
# Grok voice

Run these on the machine that runs the Grok Bot app:

```sh
~/bin/grokcdp voice status --json
~/bin/grokcdp voice <bot> --json
~/bin/grokcdp voice off
```

| Exit | Meaning |
|---|---|
| 0 | ok |
| 2 | bad bot or args |
| 3 | CDP down |
| 4 | lock busy; retry once |
| 5 | live mode failed |
| 6 | audio routing failed |
| 7 | health unsafe or unknown |

Before a manual live test, confirm hub `/health` has `call.busy=false`, use
`PATCHBAY_REQUIRE_IDLE=1 PATCHBAY_NO_ALERT=1`, and always finish with `voice off`.
Never type/send in Grok, restart the app during a call, touch the hub, or move
Chromium streams with `pactl` by hand.
