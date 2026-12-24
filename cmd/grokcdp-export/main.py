"""Export a Grok Bot conversation, files, and metadata to a local archive."""
import argparse
import base64
import hashlib
import json
import os
import re
import sys
import time
import urllib.request
from datetime import datetime, timezone
from graphlib import CycleError, TopologicalSorter
from pathlib import Path
from urllib.parse import quote, unquote, urlsplit

import websocket


MAX_FILE_BYTES = 100 * 1024 * 1024


class GrokPage:
    def __init__(self, port):
        with urllib.request.urlopen(f"http://127.0.0.1:{port}/json/list", timeout=5) as response:
            targets = json.load(response)
        target = next((t for t in targets if t["type"] == "page" and "/renderer/index.html" in t["url"]), None)
        if target is None:
            raise RuntimeError("Grok Bot's main renderer is unavailable on this CDP port")
        endpoint = urlsplit(target["webSocketDebuggerUrl"])
        if endpoint.scheme != "ws" or endpoint.hostname != "127.0.0.1" or endpoint.port != port:
            raise RuntimeError("Grok Bot's debugger must be on the configured loopback port")
        self.socket = websocket.create_connection(endpoint.geturl(), suppress_origin=True, timeout=60)
        self.request_id = 0
        self.bot_id = None

    def command(self, method, **params):
        self.request_id += 1
        self.socket.send(json.dumps({"id": self.request_id, "method": method, "params": params}))
        while True:
            response = json.loads(self.socket.recv())
            if response.get("id") != self.request_id:
                continue
            if "error" in response:
                raise RuntimeError(response["error"]["message"])
            return response["result"]

    def evaluate(self, expression):
        response = self.command("Runtime.evaluate", expression=expression, returnByValue=True, awaitPromise=True)
        if "exceptionDetails" in response:
            raise RuntimeError(response["exceptionDetails"].get("text", "App evaluation failed"))
        return response["result"].get("value")

    def call_app(self, method, arguments):
        return self.evaluate(
            "(async()=>await window.desktop.main[" + json.dumps(method) + "](" + json.dumps(arguments) + "))()"
        )

    def sidebar_bots(self):
        return self.evaluate("""[...document.querySelectorAll('button[data-agent-id][aria-label]')]
            .map(b => ({id: b.dataset.agentId, name: b.getAttribute('aria-label').split(',')[0].trim()}))""")

    def find_bot(self, query):
        matches = {bot['id']: bot['name'] for bot in self.sidebar_bots()
                   if query.casefold() in (bot['id'].casefold(), bot['name'].casefold())}
        if len(matches) != 1:
            raise RuntimeError("Expected one bot matching the name or ID in the current account")
        return next(iter(matches.items()))

    def account_id(self):
        account = self.evaluate("""(async()=>{
            const auth = await window.desktop.main.getCursorAuthStatus();
            return auth.kind === 'logged-in' ? auth.authId : null;
        })()""")
        if not account:
            raise RuntimeError("Sign in to the Grok Bot profile before exporting it")
        return account

    def select_bot(self):
        selector = json.dumps(f'button[data-agent-id="{self.bot_id}"]')
        self.evaluate(f"document.querySelector({selector})?.click()")
        for _ in range(40):
            selected = self.evaluate("""(()=>{
                const bot = document.querySelector('button[data-agent-id][aria-current=page]');
                const header = [...document.querySelectorAll('[aria-label="View conversation details"]')]
                    .find(button => button.offsetWidth && button.offsetHeight);
                const name = header?.innerText.trim();
                const label = bot?.getAttribute('aria-label');
                return name && (label === name || label?.startsWith(name + ','))
                    ? bot.dataset.agentId : null;
            })()""")
            if selected == self.bot_id:
                time.sleep(.65)
                return
            time.sleep(.25)
        raise RuntimeError("Selected bot could not be verified")

    def visible_panel(self, title):
        find = """[...document.querySelectorAll('[role=tab]')]
            .find(tab => tab.offsetWidth && tab.offsetHeight && tab.innerText.trim() === %s)""" % json.dumps(title)
        if not self.evaluate(f"(()=>{{const tab={find}; if(!tab)return false;tab.click();return true}})()"):
            raise RuntimeError(f"{title} tab unavailable for the selected bot")
        for _ in range(30):
            panel = self.evaluate(f"""(()=>{{
                const tab = {find};
                const panel = document.getElementById(tab?.getAttribute('aria-controls'));
                return panel?.offsetWidth && panel?.offsetHeight ? panel.id : null;
            }})()""")
            if panel:
                return f"document.getElementById({json.dumps(panel)})"
            time.sleep(.2)
        raise RuntimeError(f"{title} panel did not open for the selected bot")

    def read_media_resource(self, source):
        if urlsplit(source).scheme != "sand-media":
            raise ValueError("Unexpected app media source")
        frame = self.command("Page.getFrameTree")["frameTree"]["frame"]["id"]
        resource = self.command(
            "Network.loadNetworkResource", frameId=frame, url=source,
            options={"disableCache": False, "includeCredentials": True},
        )["resource"]
        stream = resource.get("stream")
        if not stream:
            raise RuntimeError("App media resource did not open")
        try:
            if not resource["success"] or resource.get("httpStatusCode") != 200:
                raise RuntimeError("App media resource did not return a complete response")
            contents = bytearray()
            while True:
                chunk = self.command("IO.read", handle=stream, size=1024 * 1024)
                contents.extend(
                    base64.b64decode(chunk["data"], validate=True) if chunk.get("base64Encoded")
                    else chunk["data"].encode("utf-8")
                )
                if len(contents) > MAX_FILE_BYTES:
                    raise ValueError("App media resource exceeds the file size limit")
                if chunk.get("eof"):
                    return bytes(contents)
        finally:
            self.command("IO.close", handle=stream)

    def download_file(self, path, expected_size=None):
        # The generic read handles documents. The original media resolver covers
        # images/audio for which the generic app read returns no bytes.
        expression = """(async()=>{
            const main = window.desktop.main;
            const account = await main.getCursorAuthStatus();
            const viewSlot = account.authId ?? account.email;
            if (account.kind !== 'logged-in' || !viewSlot) throw Error('Account unavailable');
            const {path, agentId} = %s;
            const selected = document.querySelector('button[data-agent-id][aria-current=page]');
            if (selected?.dataset.agentId !== agentId) throw Error('Selected bot changed');
            const scope = {agentId, viewSlot};
            let result;
            try { result = await main.readAttachmentBytes({path, ...scope}); }
            catch (error) { if (String(error).includes('read-abandoned')) throw error; }
            if (result?.bytes) {
                const bytes = new Uint8Array(result.bytes);
                const chunks = [];
                for (let i = 0; i < bytes.length; i += 32768) {
                    chunks.push(String.fromCharCode(...bytes.subarray(i, i + 32768)));
                }
                return {data: btoa(chunks.join('')), method: 'app-byte-read'};
            }
            const media = await main.resolveAttachmentMedia({
                source: path, inline: true, rendition: 'original', ...scope
            });
            return {src: media?.src, method: 'app-original-media'};
        })()""" % json.dumps({"path": path, "agentId": self.bot_id})
        payload = self.evaluate(expression)
        if payload.get("data") is not None:
            contents = base64.b64decode(payload["data"], validate=True)
        elif payload.get("src", "").startswith("data:"):
            header, separator, data = payload["src"].partition(",")
            if not separator or not header.endswith(";base64"):
                raise ValueError("App returned an unsupported inline media encoding")
            contents = base64.b64decode(data, validate=True)
        elif payload.get("src", "").startswith("sand-media://"):
            contents = self.read_media_resource(payload["src"])
        else:
            raise RuntimeError("App has no readable original bytes for this file")
        if len(contents) > MAX_FILE_BYTES:
            raise ValueError("App returned a file over the file size limit")
        if isinstance(expected_size, int) and len(contents) != expected_size:
            raise ValueError(f"App returned {len(contents)} bytes, expected {expected_size}")
        return contents, payload["method"]


def dump_json(out, relative_path, value):
    (out / relative_path).write_text(json.dumps(value, ensure_ascii=False, indent=2) + "\n")


def file_name(value):
    safe = re.sub(r"[^\w. -]", "_", os.path.basename(value)).strip(". ")
    return safe[:120] or "attachment"


def library_path(bot_id, key):
    if key.startswith("media:file:file://"):
        return key.removeprefix("media:file:")
    store_key, _, path = key.partition(":")
    stores = {"user-store-file": "user", "bot-store-file": "bot"}
    if store_key not in stores or not path or any(p in {"", ".", ".."} for p in path.split("/")):
        return None
    return f"/workspace/grok-bot-files/{bot_id}/{stores[store_key]}/{path}"


def save_file(out, relative_path, contents, method):
    target = out / relative_path
    target.write_bytes(contents)
    return {
        "status": "ok",
        "local_file": relative_path,
        "size": len(contents),
        "sha256": hashlib.sha256(contents).hexdigest(),
        "method": method,
    }


def capture_library(page, out):
    panel = page.visible_panel("Library")
    time.sleep(.65)
    for _ in range(100):
        expanded = page.evaluate(f"""(()=>{{
            const button = [...{panel}.querySelectorAll('button')]
                .find(b => b.offsetWidth && b.offsetHeight && b.innerText.trim() === 'Show more');
            if (!button) return false;
            button.click();
            return true;
        }})()""")
        if not expanded:
            break
        time.sleep(.35)
    else:
        raise RuntimeError("Could not reach the end of the library list")
    panels = page.evaluate(f"""(()=>{{
        const panel = {panel};
        return [{{
            text: panel.innerText,
            links: [...panel.querySelectorAll('a')].map(a => ({{
                text: a.innerText, href: a.getAttribute('href')
            }}))
        }}];
    }})()""")
    inventory = page.evaluate(f"""([...{panel}.querySelectorAll('[data-library-menu]')]
        .map(button => ({{
            key: button.dataset.libraryMenu,
            name: (button.getAttribute('aria-label') || '').replace(/^More actions for /, '')
        }})))""")
    items = list({item["key"]: item for item in inventory}.values())
    for item in items:
        item["source_path"] = library_path(page.bot_id, item["key"])
        foreign = re.search(r"/agents/([0-9a-f-]{36})/", item["key"])
        if foreign and foreign.group(1) != page.bot_id:
            raise RuntimeError("Library listed a file for another bot")
        if not item["source_path"]:
            item.update(status="unsupported", error="No app file path for this item type")
            continue
        try:
            contents, method = page.download_file(item["source_path"])
            identity = hashlib.sha256(item["key"].encode()).hexdigest()[:12]
            item.update(save_file(out, f"library/files/{identity}_{file_name(item['name'])}", contents, method))
        except Exception as exc:
            item.update(status="error", error=str(exc))
    dump_json(out, "library/items.json", items)
    meta = {}
    for method in ("listLibraryDocs", "listLibraryTeamPages", "listLibraryOrders"):
        try:
            meta[method] = page.call_app(method, {"agentId": page.bot_id})
        except Exception as exc:
            meta[method] = {"error": str(exc)}
    dump_json(out, "library/structured-listings.json", meta)
    dump_json(out, "library/visible-inventory.json", {
        "source": "visible library panel",
        "panels": panels,
        "files_downloaded": sum(item["status"] == "ok" for item in items),
        "file_count": len(items),
    })
    return items, panels, meta


def archive_attachments(page, out, entries, library_items):
    records = []
    for entry in entries:
        if entry.get("kind") != "user-attachment":
            continue
        path = entry.get("file_path")
        name = entry.get("file_name") or "attachment"
        expected_size = entry.get("byteSize")
        record = {"seq": entry.get("seq"), "entry_id": entry.get("id"), "name": name, "source_path": path}
        relative_path = f"attachments/{entry.get('seq')}_{file_name(str(entry.get('id')))}_{file_name(name)}"
        try:
            if not path:
                raise ValueError("Attachment path unavailable")
            contents, method = page.download_file(path, expected_size)
            record.update(save_file(out, relative_path, contents, method))
        except Exception as exc:
            # A stale cached path can point at a file retained under a store key.
            # Only fall back when the name and recorded byte length identify one item.
            possible = [
                item for item in library_items
                if item["status"] == "ok" and item["name"] == name
                and isinstance(expected_size, int) and item["size"] == expected_size
            ]
            if len(possible) == 1:
                item = possible[0]
                contents = (out / item["local_file"]).read_bytes()
                record.update(save_file(out, relative_path, contents, "matching-app-library-file"))
                record["library_key"] = item["key"]
            else:
                record.update(status="error", error=str(exc))
        if record["status"] == "ok":
            for item in library_items:
                if item.get("sha256") == record["sha256"] and item["name"] == name:
                    record["library_key"] = item["key"]
                    break
        records.append(record)
    dump_json(out, "attachments/manifest.json", records)
    return records


def render_conversation(out, bot_name, entries, attachments):
    by_id = {attachment["entry_id"]: attachment for attachment in attachments}
    with (out / "conversation.md").open("w") as output:
        output.write(f"# {bot_name} — cached conversation\n\n")
        output.write("The app’s scrolled transcript is in [the UI capture](ui-scrolled-conversation.md).\n\n")
        for entry in entries:
            kind = entry.get("kind", "unknown")
            role = entry.get("role") or ("bot" if kind == "send-message" else kind)
            timestamp = entry.get("timestampMs")
            when = datetime.fromtimestamp(timestamp / 1000, timezone.utc).isoformat() if timestamp else "time unavailable"
            output.write(f"### Sequence {entry.get('seq', '?')} · {role} · {when}\n\n")
            if kind == "user-attachment":
                attachment = by_id[entry.get("id")]
                path = attachment.get("local_file")
                name = attachment["name"].replace("[", "\\[").replace("]", "\\]")
                output.write(f"[{name}]({quote(path)})" if path else f"Attachment unavailable ({name})")
            elif kind == "send-message":
                message = entry.get("message") or {}
                content = message.get("content")
                output.write(content if isinstance(content, str) else json.dumps(message, ensure_ascii=False))
            elif kind == "message":
                output.write(entry.get("content") or "")
            else:
                output.write("```json\n" + json.dumps(entry, ensure_ascii=False, indent=2) + "\n```")
            output.write("\n\n")


def link_scrolled_attachments(out, bot_id, bot_name, attachments):
    source = out / "ui-scroll-rows.json"
    if not source.exists():
        return None
    capture = json.loads(source.read_text())
    if capture.get("bot_id") != bot_id:
        raise RuntimeError("Scrolled transcript does not belong to the requested bot")
    by_key = {f"{entry['entry_id']}@{entry['seq']}": entry for entry in attachments}
    for row in capture["rows"]:
        row.pop("attachment", None)
        if row.get("key") in by_key:
            row["attachment"] = by_key[row["key"]]
    dump_json(out, "ui-scroll-rows.json", capture)
    with (out / "ui-scrolled-conversation.md").open("w") as output:
        output.write(f"# {bot_name} — scrolled UI capture\n\n")
        output.write("This conversation records the rows loaded by the Grok Bot UI.\n\n")
        for row in capture["rows"]:
            contents = row.get("text", "").strip()
            attachment = row.get("attachment")
            if not contents and not attachment:
                continue
            output.write(f"---\n\n{row.get('time') or 'Time unavailable'} · "
                         f"{row.get('role') or 'Role unavailable'}\n\n")
            if contents:
                output.write(contents + "\n\n")
            if attachment and attachment.get("local_file"):
                name = attachment["name"].replace("[", "\\[").replace("]", "\\]")
                path = quote(attachment["local_file"])
                output.write(f"[{name}]({path})\n\n")
    return capture.get("coverage")


def capture_about_and_routines(page, out, bot_name):
    page.evaluate("document.querySelector('[role=dialog] button[aria-label=\"Close dialog\"]')?.click()")
    panel = page.visible_panel("Activity")
    about = page.evaluate(f"""{panel}.querySelector('button[aria-label="Bot description"]')?.textContent || null""")
    if about is None:
        raise RuntimeError("About section unavailable")
    (out / "about.md").write_text(f"# {bot_name} — About\n\n{about}\n")
    buttons = page.evaluate(f"""([...{panel}.querySelectorAll(
            'button[data-automation-row], button[aria-label^="Open routine "]')]
        .filter(button => button.offsetWidth && button.offsetHeight)
        .map(button => ({{
            id: button.dataset.automationRow,
            label: button.getAttribute('aria-label') || button.innerText.split('\\n')[0],
        }})))""")
    routines = []
    for button in buttons:
        identity = ("b.dataset.automationRow===" + json.dumps(button["id"])) if button.get("id") else (
            "b.getAttribute('aria-label')===" + json.dumps(button["label"])
        )
        page.evaluate(f"[...{panel}.querySelectorAll('button')].find(b=>{identity})?.click()")
        time.sleep(.5)
        page.evaluate("""[...document.querySelectorAll('[role=dialog] button')]
            .find(button => button.textContent.trim() === 'Show more')?.click()""")
        time.sleep(.3)
        details = page.evaluate(r"""(()=>{
            const dialog = document.querySelector('[role=dialog]');
            return dialog?.innerText.split(/\nWebhook\n/)[0].trim();
        })()""")
        if not details:
            raise RuntimeError(f"Routine dialog unavailable ({button['label']})")
        routines.append({**button, "visible_details": details, "webhook_credentials_exported": False})
        page.evaluate("document.querySelector('[role=dialog] button[aria-label=\"Close dialog\"]')?.click()")
    dump_json(out, "routines/visible-routines.json", routines)
    return routines


def account_cache(profile, account_id):
    store = profile / "sand-client-persistence"
    prefix = "sand.client.slice.account."
    for path in store.glob("*.blob"):
        try:
            name = path.stem.upper()
            key = base64.b32decode(name + "=" * (-len(name) % 8)).decode()
        except ValueError:
            continue
        if not key.startswith(prefix):
            continue
        key = key[len(prefix):]
        if key.endswith(".roster.last-roster"):
            scope, cache_key = key.removesuffix(".roster.last-roster"), "roster.last-roster"
        else:
            scope, separator, bot_id = key.rpartition(".transcript.replicas.")
            if not separator:
                continue
            cache_key = f"transcript.replicas.{bot_id}"
        if unquote(scope) == account_id:
            yield cache_key, path


def list_bots(page, profile, account_id):
    cache = dict(account_cache(profile, account_id))
    sidebar = {bot["id"]: bot["name"] for bot in page.sidebar_bots()}
    roster_path = cache.get("roster.last-roster")
    roster = json.loads(roster_path.read_text())["value"]["rows"] if roster_path else []
    names = {row["id"]: row["name"] for row in roster}
    for bot_id, name in sidebar.items():
        names.setdefault(bot_id, name)
    return sorted(({
        "id": bot_id,
        "name": name,
        "in_sidebar": bot_id in sidebar,
        "has_cached_transcript": f"transcript.replicas.{bot_id}" in cache,
    } for bot_id, name in names.items()), key=lambda bot: (bot["name"].casefold(), bot["id"]))


def read_cached_transcript(profile, account_id, bot_id, bot_name):
    target = f"transcript.replicas.{bot_id}"
    for key, path in account_cache(profile, account_id):
        if key == target:
            entries = json.loads(path.read_text())["value"]["entries"]
            entries.sort(key=lambda entry: (entry.get("seq") is None, entry.get("seq") or 0))
            return {"source": "local transcript replica", "totalEntries": len(entries),
                    "chats": [{"agentId": bot_id, "name": bot_name, "entries": entries}]}
    raise RuntimeError("No transcript replica for this bot and the signed-in account in the supplied profile")


def capture_transcript(page, out, max_scroll_steps):
    viewport = "document.querySelector('.sand-chat-stage .ui-scroll-area__viewport')"
    page.evaluate(f"(()=>{{const view={viewport};if(!view)throw Error('Conversation unavailable');view.scrollTop=view.scrollHeight}})()")
    time.sleep(1)
    rows = {}
    order = TopologicalSorter()
    stable_top = 0
    previous = None
    for _ in range(max_scroll_steps):
        snapshot = page.evaluate("""(()=>{
            if (document.querySelector('button[data-agent-id][aria-current=page]')?.dataset.agentId !== %s)
                throw Error('Selected bot changed during capture');
            const e = %s;
            if (!e) throw Error('Conversation unavailable');
            const rows = [...e.querySelectorAll('.sand-virtual-transcript__row[data-index][data-row-key]')]
                .map(r => ({key: r.dataset.rowKey, index: +r.dataset.index, role: r.dataset.role || '',
                    time: r.querySelector('time')?.getAttribute('datetime') || null, text: r.innerText}))
                .sort((a, b) => a.index - b.index);
            return {top: e.scrollTop, height: e.scrollHeight, rows};
        })()""" % (json.dumps(page.bot_id), viewport))
        # Virtual indexes may be reused when the app loads earlier pages. Preserve
        # chronological order using adjacent row keys from overlapping snapshots.
        keys = list(dict.fromkeys(row['key'] for row in snapshot['rows']))
        for index, key in enumerate(keys):
            order.add(key, *keys[max(0, index - 1):index])
        rows.update((row['key'], row) for row in snapshot['rows'])
        current = (snapshot['height'], len(rows))
        stable_top = stable_top + 1 if snapshot['top'] < 2 and current == previous else 0
        if stable_top >= 5:
            break
        previous = current
        page.evaluate(f"(()=>{{const view={viewport};view.scrollTop=Math.max(0,view.scrollTop-view.clientHeight*.7)}})()")
        time.sleep(.5)

    try:
        order.prepare()
    except CycleError as exc:
        raise RuntimeError("Visible transcript order changed during capture") from exc
    ordered = []
    ambiguous = 0
    while order.is_active():
        ready = order.get_ready()
        if len(ready) != 1:
            ambiguous += len(ready)
        for key in ready:
            ordered.append({**rows[key], "display_order": len(ordered)})
        order.done(*ready)
    dump_json(out, "ui-scroll-rows.json", {
        "source": "visible UI rows", "bot_id": page.bot_id, "rows": ordered,
        "coverage": {"top_stable": stable_top >= 5, "ordered_rows": len(ordered),
                     "ambiguous_order_rows": ambiguous},
    })


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("bot", nargs="?", help="exact bot name or ID in the running profile")
    parser.add_argument("--list", action="store_true", help="list bot names and IDs as JSON without exporting")
    parser.add_argument("--profile", type=Path, required=True, help="running app's user data directory")
    parser.add_argument("--output", type=Path, help="archive root for this account (required for export)")
    parser.add_argument("--port", type=int, default=9230, help="local CDP port (default: 9230)")
    parser.add_argument("--max-scroll-steps", type=int, default=250, help="maximum scroll actions (default: 250)")
    args = parser.parse_args()
    if not 1 <= args.port <= 65535 or args.max_scroll_steps < 1:
        parser.error("port must be 1–65535 and max-scroll-steps must be positive")
    if args.list and args.bot is not None:
        parser.error("omit the bot argument when listing")
    if not args.list and (args.bot is None or args.output is None):
        parser.error("a bot name or ID and --output are required for export")
    os.umask(0o077)
    page = GrokPage(args.port)
    try:
        account = page.account_id()
        profile = args.profile.expanduser()
        if args.list:
            print(json.dumps(list_bots(page, profile, account), ensure_ascii=False, indent=2))
            return
        page.bot_id, bot_name = page.find_bot(args.bot)
        if not re.fullmatch(r"[a-zA-Z0-9_-]+", page.bot_id):
            raise RuntimeError("Unexpected bot ID")
        out = args.output.expanduser() / f"{file_name(bot_name)}_{page.bot_id}"
        page.select_bot()
        read_cached_transcript(profile, account, page.bot_id, bot_name)
        for subdirectory in ("attachments", "library/files", "routines"):
            (out / subdirectory).mkdir(mode=0o700, parents=True, exist_ok=True)
        capture_transcript(page, out, args.max_scroll_steps)
        if page.account_id() != account:
            raise RuntimeError("Signed-in account changed during export")
        data = read_cached_transcript(profile, account, page.bot_id, bot_name)
        dump_json(out, "transcript.json", data)
        entries = data["chats"][0]["entries"]
        if not page.evaluate("""[...document.querySelectorAll('[role=tab]')].some(t => t.offsetWidth
                && t.offsetHeight && t.innerText.trim() === 'Activity')"""):
            page.evaluate("document.querySelector('button[aria-label=\"View conversation details\"]')?.click()")
        routines = capture_about_and_routines(page, out, bot_name)
        items, panels, structured = capture_library(page, out)
        attachments = archive_attachments(page, out, entries, items)
        render_conversation(out, bot_name, entries, attachments)
        scroll_coverage = link_scrolled_attachments(out, page.bot_id, bot_name, attachments)
    finally:
        page.socket.close()

    attachment_count = sum(item["status"] == "ok" for item in attachments)
    files_count = sum(item["status"] == "ok" for item in items)
    issues = []
    if not scroll_coverage or not scroll_coverage["top_stable"] or scroll_coverage["ambiguous_order_rows"]:
        issues.append("The visible transcript did not stabilize at the top in a verifiable order")
    if attachment_count != len(attachments):
        issues.append("Some cached attachments could not be downloaded")
    if files_count != len(items):
        issues.append("Some library items could not be downloaded")
    if any(result.get("error") or result.get("pages") or result.get("docs") or result.get("orders")
           or result.get("isComplete") is False or result.get("isDegraded")
           for result in structured.values()):
        issues.append("Some structured library listings require further export or verification")
    empty = bool(panels) and not items and all(
        "Pages, files, and apps this Bot makes show up here" in panel["text"] for panel in panels
    )
    if not empty and not items:
        issues.append("Library file inventory availability could not be verified")
    dump_json(out, "export-status.json", {
        "attachment_entries": len(attachments),
        "attachment_failures": len(attachments) - attachment_count,
        "library_file_count": len(items),
        "library_files_downloaded": files_count,
        "library_empty_observed": empty,
        "routines": len(routines),
        "issues": issues,
        "scroll_coverage": scroll_coverage,
        "full_history_verified": False,
    })
    print(f"{bot_name}: {attachment_count}/{len(attachments)} attachments, "
          f"{files_count}/{len(items)} library items, {len(routines)} routines")
    print(f"Archive: {out}")
    if issues:
        raise SystemExit("Incomplete export. " + ". ".join(issues))


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, websocket.WebSocketException) as exc:
        print(f"Export failed: {exc}", file=sys.stderr)
        sys.exit(1)
