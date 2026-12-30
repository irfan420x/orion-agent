"""Start a local, temporary browser shared by one user and Orion."""
import argparse
import asyncio
import contextlib
import hmac
import os
from pathlib import Path
import secrets
import signal

from aiohttp import web
from playwright.async_api import Error as BrowserError, async_playwright

from bridge import PORT
from configure import read_config
from engine import Live, DEMO, HERE, origin


def build_app(live, agent_key, owner_key, port=PORT):
    host = f"127.0.0.1:{port}"

    @web.middleware
    async def protect(request, handler):
        if request.host != host or request.headers.get("Origin", "http://" + host) != "http://" + host:
            raise web.HTTPForbidden()
        if request.method == "POST":
            key = agent_key if request.path == "/agent" else owner_key
            if not hmac.compare_digest(request.headers.get("Authorization", "").encode(),
                                       ("Bearer " + key).encode()):
                raise web.HTTPUnauthorized()
        response = await handler(request)
        response.headers.update({"Cache-Control": "no-store", "Referrer-Policy": "no-referrer",
            "X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY",
            "Content-Security-Policy": "default-src 'none'; style-src 'self'; script-src 'self'; "
            "img-src blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"})
        return response

    app = web.Application(middlewares=[protect], client_max_size=65536)

    async def assets(request):
        name = request.path[1:] or "index.html"
        return web.Response(body=(HERE / "ui" / name).read_bytes(), content_type={
            "index.html": "text/html", "app.js": "text/javascript", "style.css": "text/css"}[name],
            charset="utf-8")

    async def rpc(request):
        try:
            obj = await request.json()
            if not isinstance(obj, dict):
                raise ValueError("Expected an object")
            if request.path == "/agent":
                result = await live.agent(obj["name"], obj["arguments"])
            elif obj["op"] == "state":
                result = live.info()
            else:
                result = await live.human(obj)
        except ValueError as exc:
            result = {"error": str(exc)[:180]}
        except (KeyError, TypeError, AttributeError, BrowserError, asyncio.TimeoutError):
            result = {"error": "Command failed. Inspect the current page before retrying."}
        return web.json_response(result)

    async def frame(request):
        page, epoch = live.page, live.epoch
        if not page or page.is_closed():
            return web.Response(status=204)
        try:
            image = await page.screenshot(type="jpeg", quality=77, timeout=2400)
        except BrowserError:
            return web.Response(status=204)
        if epoch != live.epoch:
            return web.Response(status=204)
        return web.Response(body=image, content_type="image/jpeg", headers={"X-Frame-Epoch": str(epoch)})

    for path in ("/", "/app.js", "/style.css"):
        app.router.add_get(path, assets)
    app.router.add_post("/agent", rpc)
    app.router.add_post("/owner", rpc)
    app.router.add_post("/frame", frame)
    return app


async def run(args):
    sites = set()
    if args.demo:
        sites.add(DEMO)
    for value in args.allow or []:
        site = origin(value)
        if not site or site != value.rstrip("/").lower() or site == DEMO:
            raise ValueError("Pass one exact HTTPS origin per --allow, without a path or credentials.")
        sites.add(site)
    config, _ = read_config(args.data_dir.expanduser() / "mcp.json")
    server = config.get("mcpServers", {}).get("live", {})
    key = server.get("env", {}).get("LIVE_AGENT_KEY")
    if not key and args.demo:
        key = secrets.token_urlsafe(32)
        print("Viewer-only demo. To connect Orion, run configure.py --install first.")
    if not isinstance(key, str) or len(key) < 32:
        raise ValueError("No valid adapter key. Configure the Orion data directory first.")
    owner = secrets.token_urlsafe(32)
    store = Live(sites, args.demo)
    stop = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGTERM, signal.SIGINT):
        loop.add_signal_handler(sig, stop.set)
    async with async_playwright() as pw:
        await store.start(pw, args.chromium, args.visible)
        runner = web.AppRunner(build_app(store, key, owner), access_log=None)
        try:
            await runner.setup()
            await web.TCPSite(runner, "127.0.0.1", PORT).start()
            print("Private viewer link. Keep this terminal open and the link secret.", flush=True)
            print(f"http://127.0.0.1:{PORT}/#{owner}", flush=True)
            print("Owner controls the session. Choose Allow Orion to start. Ctrl+C ends the session.", flush=True)
            store.browser.on("disconnected", lambda _: stop.set())
            await stop.wait()
        finally:
            await runner.cleanup()
            with contextlib.suppress(BrowserError):
                await store.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--demo", action="store_true", help="Only serve the local example form")
    mode.add_argument("--allow", action="append", help="Allowed HTTPS origin, repeat for required sites/CDNs")
    parser.add_argument("--data-dir", type=Path, default=Path.home()/".orion")
    parser.add_argument("--visible", action="store_true", help="Also show Chromium on the Linux desktop")
    parser.add_argument("--chromium", help="Absolute path to a trusted Chromium executable")
    options = parser.parse_args()
    os.umask(0o077)
    try:
        asyncio.run(run(options))
    except (OSError, BrowserError, ValueError) as exc:
        parser.exit(1, "Unable to start Orion Live: " + str(exc).splitlines()[0][:250] + "\n")
