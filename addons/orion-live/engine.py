"""A single, disposable browser context for one trusted Orion user."""
import asyncio
import contextlib
import re
import secrets
from pathlib import Path
from urllib.parse import urlsplit

from playwright.async_api import Error as BrowserError

import bridge

HERE = Path(__file__).resolve().parent
TARGETS = (HERE / "targets.js").read_text(encoding="utf-8")
DEMO = "https://try.orion.test"
SIZE = {"width": 1280, "height": 720}


def origin(url):
    try:
        parts = urlsplit(url)
        host = parts.hostname or ""
        if (parts.scheme != "https" or parts.username is not None or parts.password is not None
                or not re.fullmatch(r"(?:[a-z0-9-]+\.)+[a-z][a-z0-9-]*", host)
                or host.endswith((".local", ".localhost", ".internal"))
                or parts.port not in (443, None) or "\\" in url or any(c.isspace() for c in url)):
            return ""
        return "https://" + host
    except ValueError:
        return ""


class Live:
    def __init__(self, sites, demo=False):
        self.sites = set(sites)
        self.demo = demo
        self.owner = True
        self.lock = asyncio.Lock()
        self.changed = asyncio.Event()
        self.taking = False
        self.pages = {}
        self.serial = 0
        self.active = None
        self.epoch = 0
        self.snapshot = None
        self.last = "Waiting for owner"
        self.blocked = []
        self.busy = False
        self.demo_task = None

    @property
    def page(self):
        return self.pages.get(self.active)

    def invalidate(self):
        self.epoch += 1
        self.changed.set()
        self.changed = asyncio.Event()

    def register(self, page):
        if page in self.pages.values():
            return
        self.serial += 1
        tab = self.serial
        self.pages[tab] = page
        # Unexpected popups must never steal an in-flight action or wait.
        if self.active is None:
            self.active = tab
            self.invalidate()

        def navigation(frame):
            if self.page == page and frame == page.main_frame:
                self.invalidate()

        def remove():
            self.pages.pop(tab, None)
            if tab == self.active:
                self.active = max(self.pages, default=None)
                self.invalidate()

        page.on("framenavigated", navigation)
        page.on("close", remove)
        page.on("crash", remove)

    def note_blocked(self, site):
        if site and site not in self.blocked:
            self.blocked = (self.blocked + [site])[-8:]

    async def route(self, route):
        site = origin(route.request.url)
        if self.demo and site == DEMO:
            return await route.fulfill(content_type="text/html", path=HERE / "ui/demo.html")
        if self.demo or site not in self.sites:
            self.note_blocked(site)
            return await route.abort("blockedbyclient")
        await route.continue_()

    async def socket(self, ws):
        site = origin(ws.url.replace("wss://", "https://", 1))
        if not self.demo and site in self.sites:
            ws.connect_to_server()
        else:
            await ws.close()

    async def start(self, pw, chromium=None, visible=False):
        self.mode = "visible" if visible else "headless"
        self.browser = await pw.chromium.launch(executable_path=chromium, headless=not visible,
                                                chromium_sandbox=True,
                                                args=["--disable-background-networking"])
        self.ctx = await self.browser.new_context(viewport=SIZE, service_workers="block",
                                                  accept_downloads=False, reduced_motion="reduce")
        self.ctx.set_default_timeout(4500)
        self.ctx.set_default_navigation_timeout(12000)
        await self.ctx.route("**/*", self.route)
        await self.ctx.route_web_socket("**/*", self.socket)
        self.ctx.on("page", self.register)
        page = await self.ctx.new_page()
        if self.demo:
            await page.goto(DEMO + "/")

    async def clear(self):
        old, self.snapshot = self.snapshot, None
        if old:
            with contextlib.suppress(BrowserError):
                await old[1].dispose()

    async def close(self):
        if self.demo_task:
            self.demo_task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await self.demo_task
        await self.clear()
        await self.browser.close()

    def status(self):
        return {"control": "owner" if self.owner else "orion",
                "connected": self.browser.is_connected(), "mode": self.mode,
                "tab": self.active, "epoch": self.epoch}

    def tab_list(self):
        return [{"tab": k, "origin": origin(p.url) or "blank", "active": k == self.active}
                for k, p in self.pages.items() if not p.is_closed()]

    def info(self):
        return {**self.status(), "tabs": self.tab_list(), "epoch": self.epoch,
                "action": self.last, "active": self.active, "blocked": self.blocked,
                "playing": self.demo_task is not None, "sites": sorted(self.sites), "busy": self.busy, "demo": self.demo}

    async def switch(self, tab):
        if tab not in self.pages:
            raise ValueError("Unknown tab. List tabs again.")
        self.active = tab
        self.invalidate()
        await self.page.bring_to_front()

    def allowed(self, url):
        return origin(url) in self.sites

    async def navigate(self, url, new=False):
        if not self.allowed(url):
            raise ValueError("Origin not approved. Ask the owner to review the site list.")
        if new or self.page is None:
            if len(self.pages) >= 12:
                raise ValueError("Tab limit reached")
            opened = await self.ctx.new_page()
            await self.switch(next(k for k, p in self.pages.items() if p is opened))
        page = self.page
        response = await page.goto(url, wait_until="domcontentloaded")
        if page is not self.page or not self.allowed(page.url):
            raise ValueError("Navigation left the approved sites.")
        return {"origin": origin(page.url), "http": response.status if response else None,
                "tab": self.active}

    async def look(self, args):
        await self.clear()
        page, version = self.page, self.epoch
        handle = await page.evaluate_handle(TARGETS, {"offset": args.get("offset", 0),
                                                     "text_offset": args.get("text_offset", 0),
                                                     "prefix": str(secrets.randbits(64))})
        self.snapshot = (version, handle)
        view = await handle.evaluate("s => s.view")
        if version != self.epoch:
            raise ValueError("Tab changed. Take another look.")
        return {**view, "tab": self.active, "epoch": version}

    @staticmethod
    def visible_text(page, text, exact=False):
        return page.get_by_text(text, exact=exact).filter(visible=True).first

    async def wait_visible(self, page, text, *, exact=False):
        # Wake immediately on navigation or owner takeover. A hidden match
        # must not mask a later visible match.
        changed, tab = self.changed, self.active
        visible = self.visible_text(page, text, exact)
        watch = asyncio.create_task(visible.wait_for(state="visible", timeout=5000))
        interrupted = asyncio.create_task(changed.wait())
        try:
            await asyncio.wait((watch, interrupted), return_when=asyncio.FIRST_COMPLETED)
        finally:
            for task in (watch, interrupted):
                task.cancel()
            await asyncio.gather(watch, interrupted, return_exceptions=True)
        if changed.is_set() or self.page is not page or self.taking:
            raise ValueError("Context changed during wait. Check tabs and control.")
        watch.result()
        return {"visible": True, "tab": tab, "epoch": self.epoch}

    async def dispatch(self, name, args):
        if name == "status":
            return self.status()
        if args.get("require_mode", self.mode) != self.mode:
            raise ValueError(f"Mode mismatch. Browser is {self.mode}. Stop and check status.")
        if self.owner:
            raise ValueError("Owner has control. Wait for the owner to resume in the viewer.")
        if name == "look":
            self.last = "Inspecting page"
        else:
            self.last = {"type": "Filling a field", "wait_text": "Checking result",
                         "click": "Activating a control", "select": "Choosing an option"}.get(
                             name, name.replace("_", " ").capitalize())
        if name == "handoff":
            self.owner = True
            self.invalidate()
            await self.clear()
            return self.status()
        if name == "tabs":
            return {"tabs": self.tab_list()}
        if name == "switch":
            await self.switch(args["tab"])
            return {"tab": self.active}
        if name == "open":
            self.invalidate()
            return await self.navigate(args["url"], args.get("new_tab", False))
        page = self.page
        if not page or not self.allowed(page.url):
            raise ValueError("No approved page. Use open or switch.")
        if name == "look":
            return await self.look(args)
        if name == "wait_text":
            return await self.wait_visible(page, args["text"])
        if name in ("back", "scroll"):
            self.invalidate()
            if name == "back":
                await page.go_back(wait_until="domcontentloaded")
            else:
                await page.evaluate("n => window.scrollBy({top:n,behavior:'instant'})", args["pixels"])
            return {"done": True}
        if not self.snapshot or self.snapshot[0] != self.epoch:
            raise ValueError("Stale reference. Use look again.")
        _, handle = self.snapshot
        self.invalidate()
        version = self.epoch
        try:
            # A Playwright timeout cannot cancel a pending JS promise.
            # Let only non-writing preflight suspend inside the page.
            target = {"ref": args["ref"], "name": args["name"]}
            await handle.evaluate("(s, target) => s.prepare(target)", target)
            evidence = args.get("expect_text")
            if evidence and await self.visible_text(page, evidence, exact=True).is_visible():
                raise ValueError("Evidence already visible. No click dispatched. Inspect the page.")
            if self.epoch != version or self.page is not page or self.taking or self.owner:
                raise ValueError("Context changed before dispatch. No action sent.")
            result = await handle.evaluate("(s, action) => s.act(action)", {"op": name, "args": args})
            if name == "click" and evidence and not result.get("cancelled"):
                if self.epoch != version or self.page is not page or self.taking:
                    raise ValueError("Page changed after click. Inspect the active tab. Do not repeat.")
                try:
                    await self.wait_visible(page, evidence, exact=True)
                except (ValueError, BrowserError):
                    raise ValueError("Click dispatched. Outcome unverified. Inspect before any retry.") from None
                result = {"dispatched": True, "verified": True, "scope": "newly visible text only"}
            if name in ("type", "select"):
                for delay in (0.1, 0.3, 0.5):
                    await asyncio.sleep(delay)
                    if (self.epoch != version
                            or not await handle.evaluate("(s, ref) => s.verify(ref)", args["ref"])
                            or self.epoch != version):
                        raise ValueError("Readback mismatch. Inspect manually before any retry.")
                result["verified"] = True
                result["scope"] = "field readback only, verify the page outcome separately"
            if page is not self.page or self.taking:
                raise ValueError("Context changed after dispatch. Inspect before any retry.")
            return {**result, "tab": self.active, "epoch": self.epoch}
        finally:
            await self.clear()

    async def agent(self, name, args):
        bridge.validate(name, args)
        if self.demo_task and self.demo_task != asyncio.current_task() and name != "status":
            raise ValueError("Local example running. Wait for owner control.")
        if name == "status":
            return self.status()
        if self.taking or self.lock.locked():
            raise ValueError("Browser busy. No action queued.")
        async with self.lock:
            self.busy = True
            try:
                return await asyncio.wait_for(self.dispatch(name, args), 17)
            except BrowserError as exc:
                # Never send page content, browser logs or submitted values in errors.
                msg = str(exc).splitlines()[0]
                match = re.search(r"Error: (changed|ambiguous|stale|moving|unstable|covered|focus|wrong_type|invalid_choice|invalid_length)$", msg)
                if args.get("keyboard") or args.get("pointer"):
                    raise ValueError("Partial input possible. Check the active tab before any retry.") from None
                if match:
                    raise ValueError("Target refused (" + match[1] + "). Use look again.") from None
                raise ValueError("Browser state uncertain. Inspect the active tab before retrying.") from None
            except asyncio.TimeoutError:
                self.invalidate()
                raise ValueError("Timed out. Outcome unknown. Inspect before retrying.") from None
            finally:
                self.busy = False

    async def example(self):
        complete = False
        try:
            await self.agent("open", {"url": DEMO + "/"})
            for op, label, extra in [
                ("type", "Display name", {"text": "Irfan"}),
                ("type", "Contact email", {"text": "demo@example.org"}),
                ("select", "Session", {"label": "Afternoon"}),
                ("click", "Review details", {}),
            ]:
                await asyncio.sleep(0.85)
                page = await self.agent("look", {})
                item, = (r for r in page["controls"] if r["name"] == label and "ref" in r)
                await self.agent(op, {"ref": item["ref"], "name": label, **extra})
                self.last = "Demo / " + label
            await self.agent("wait_text", {"text": "Ready for review"})
            complete = True
        except (BrowserError, ValueError, KeyError):
            pass
        finally:
            async with self.lock:
                self.owner = True
                self.demo_task = None
                self.invalidate()
                await self.clear()
                self.last = "Demo ready for your review" if complete else "Demo paused"

    async def human(self, args):
        op = args["op"]
        if op == "take":
            self.taking = True
            self.invalidate()
            try:
                # Never cancel an in-flight write and then silently replay it.
                async with self.lock:
                    self.owner = True
                    self.last = "Manual control"
                    await self.clear()
                    return self.info()
            finally:
                self.taking = False
        async with self.lock:
            if op == "demo" and self.demo and self.owner and not self.demo_task:
                self.owner = False
                self.invalidate()
                self.demo_task = asyncio.create_task(self.example())
                return self.info()
            if op == "resume" and self.demo_task:
                raise ValueError("Waiting for the demo to stop")
            if op == "resume":
                self.invalidate()
                await self.clear()
                self.owner = False
                self.last = "Orion ready"
                return self.info()
            if not self.owner or args.get("epoch") != self.epoch:
                raise ValueError("Control or tab changed. Refresh the view.")
            if op == "switch":
                await self.switch(args["tab"])
            elif op == "open":
                self.invalidate()
                await self.navigate(args["url"])
            elif op == "close" and self.page:
                await self.page.close()
            elif self.page and self.allowed(self.page.url):
                if op == "click":
                    x, y = args["x"], args["y"]
                    if not (0 <= x < SIZE["width"] and 0 <= y < SIZE["height"]):
                        raise ValueError("Outside viewport")
                    await self.page.mouse.click(x, y)
                elif op == "wheel":
                    await self.page.mouse.wheel(0, max(-1200, min(1200, args["dy"])))
                elif op == "text":
                    await self.page.keyboard.insert_text(args["text"][:4096])
                elif op == "key" and args["key"] in ("Tab", "Shift+Tab", "Enter", "Space", "Escape",
                    "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Backspace", "Delete", "Control+a"):
                    await self.page.keyboard.press(args["key"])
                else:
                    raise ValueError("Unknown command")
            else:
                raise ValueError("Open an approved page first.")
            return self.info()
