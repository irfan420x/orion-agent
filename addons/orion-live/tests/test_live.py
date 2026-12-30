"""Offline browser integration tests. No third-party site or account is used."""
import asyncio
import json
import os
from pathlib import Path
import sys
import tempfile
import unittest

import aiohttp
from aiohttp import web
from playwright.async_api import async_playwright

from bridge import PORT, TOOLS
from configure import install, upgrade
from engine import Live, DEMO, origin
from serve import build_app


class LocalTests(unittest.TestCase):
    def test_site_validation(self):
        for bad in ["file:///etc/test","http://example.org","https://example.org@localhost",
                    "https://0.0.0.0","https://localhost","https://foo.local","https://x.org:444/",
                    "https://fake.org\\@example.org/"]:
            self.assertFalse(origin(bad))
        self.assertEqual(origin("https://Example.ORG/data"), "https://example.org")

    def test_config_preserves_others(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = root / "mcp.json"
            old = b'{"mcpServers":{"other":{"command":"/usr/bin/true"}}}'
            config.write_bytes(old)
            install(root)
            self.assertEqual(next(root.glob("mcp.json.pre*")).read_bytes(), old)
            current = json.loads(config.read_bytes())["mcpServers"]
            self.assertTrue(current["live"]["sandbox"])
            self.assertEqual(current["other"]["command"], "/usr/bin/true")
            self.assertEqual(config.stat().st_mode & 0o777, 0o600)
            with self.assertRaises(ValueError):
                install(root)
            saved = config.read_bytes()
            upgrade(root)
            adapter = root / "sandbox-mcp-live/work/orion_live.py"
            adapter.write_text("# local customization")
            with self.assertRaisesRegex(ValueError, "preserved"):
                upgrade(root)
            self.assertEqual(adapter.read_text(), "# local customization")
            self.assertEqual(config.read_bytes(), saved)


async def examine(case):
    """Share one clean offline process across independent scenarios."""
    async with async_playwright() as pw:
        live = Live({DEMO}, demo=True)
        await live.start(pw, os.getenv("LIVE_CHROMIUM"), visible=os.getenv("LIVE_VISIBLE") == "1")
        try:
            await scenarios(case, live, pw)
        finally:
            await live.close()


async def scenarios(case, live, pw):
    agent = live.agent
    page = live.page
    with case.assertRaisesRegex(ValueError,"Owner"):
        await agent("look", {})
    await live.human({"op":"resume"})

    async def target(name):
        data = await agent("look", {})
        [item] = [c for c in data["controls"] if c["name"] == name]
        return {"ref":item["ref"], "name":name}

    # Reproduction 1: focus moves after the very first input event.
    await page.set_content("""<input id="one" name="q" oninput="document.querySelector('#two').focus()">
        <input id="two" aria-label="other">
        <button id="a" onmouseenter="this.style.display='none'" onclick="window.last='A'">Save as draft</button>
        <button style="min-width:180px" id="b" onclick="window.last='B'">Continue</button>
        <button>Details</button><button>Details</button>""")
    row = await target("q")
    result = await agent("type", {**row,"text":"abc"})
    case.assertTrue(result["verified"])
    case.assertEqual(await page.locator("input").evaluate_all("els=>els.map(x=>x.value)"), ["abc",""])
    with case.assertRaisesRegex(ValueError,"Stale"):
        await agent("type", {**row,"text":"do not retry"})
    # Reproduction 2: an old coordinate would land on the second button on hover.
    await agent("click", await target("Save as draft"))
    case.assertEqual(await page.evaluate("window.last"), "A")
    data = await agent("look", {})
    case.assertEqual(sum(c.get("manual")=="Ambiguous name" for c in data["controls"]),2)
    print("PASS focus shift, stale reference, moving target, duplicate labels")
    for i in range(20):
        await page.evaluate("window.last=null")
        value = f"বাংলা {i}"
        case.assertTrue((await agent("type", {**await target("q"), "text":value}))["verified"])
        case.assertEqual(await page.locator("#one").input_value(),value)
        case.assertEqual(await page.locator("#two").input_value(),"")
        await agent("click",await target("Save as draft"))
        case.assertEqual(await page.evaluate("window.last"), "A")
    print("PASS 20 repeated focus and click pairs")

    await page.set_content('<button onclick="window.count=1">Next</button>')
    row = await target("Next")
    with case.assertRaisesRegex(ValueError,"changed"):
        await agent("click", {**row,"name":"Nex"})
    row = await target("Next")
    await page.evaluate("document.querySelector('button').outerHTML='<button>Next</button>'")
    with case.assertRaisesRegex(ValueError,"changed"):
        await agent("click", row)
    row = await target("Next")
    await page.evaluate("document.body.insertAdjacentHTML('beforeend','<div style=\"position:fixed;inset:0\"></div>')")
    with case.assertRaisesRegex(ValueError,"covered"):
        await agent("click", row)
    await page.set_content('<input name="Display" oninput="setTimeout(()=>this.value=\'\',50)">')
    with case.assertRaisesRegex(ValueError,"Readback"):
        await agent("type", {**await target("Display"),"text":"Example"})
    print("PASS wrong labels, replacement nodes, overlays and delayed reset")

    await page.set_content("""<input aria-label="Password" type="password" value="fixture-secret">
        <input name="otp" autocomplete="one-time-code"><button>Create account</button>""")
    view = await agent("look", {})
    case.assertTrue(all("ref" not in x for x in view["controls"]))
    case.assertNotIn("fixture-secret",json.dumps(view))
    with case.assertRaisesRegex(ValueError,"not approved"):
        await agent("open", {"url":"https://elsewhere.test"})
    await agent("open", {"url":DEMO+"/"})
    row = await target("Display name")
    await agent("open", {"url":DEMO+"/two","new_tab":True})
    case.assertEqual(len((await agent("tabs",{}))["tabs"]),2)
    await live.page.close()
    case.assertIs(live.page,page)
    with case.assertRaisesRegex(ValueError,"Stale"):
        await agent("type", {**row,"text":"bad"})
    await agent("handoff",{})
    with case.assertRaisesRegex(ValueError,"Owner"):
        await agent("tabs",{})
    print("PASS private fields, final confirmation, site checks, tab closure and owner control")
    await transport_test(case, live, pw)


async def transport_test(case, live, pw):
    # Run the sandbox adapter as an isolated Python process using the same NDJSON
    # framing, runtime arguments and protocol version as Orion.
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        install(root)
        cfg = json.loads((root/"mcp.json").read_bytes())["mcpServers"]["live"]
        owner = "local-test-owner"
        server = web.AppRunner(build_app(live,cfg["env"]["LIVE_AGENT_KEY"],owner),access_log=None)
        await server.setup()
        await web.TCPSite(server,"127.0.0.1",PORT).start()
        url = f"http://127.0.0.1:{PORT}"
        async with aiohttp.ClientSession() as client:
            for route in ["/owner","/frame","/agent"]:
                async with client.post(url+route,json={}) as res:
                    case.assertEqual(res.status,401)
            async with client.post(url+"/agent",json={},headers={"Authorization":"Bearer "+owner}) as res:
                case.assertEqual(res.status,401)
            async with client.post(url+"/owner",json={},headers={"Origin":"https://elsewhere.test"}) as res:
                case.assertEqual(res.status,403)

        proc = await asyncio.create_subprocess_exec(cfg["command"], *cfg["args"][:-1],
            str(root/"sandbox-mcp-live/work/orion_live.py"), env=cfg["env"],
            stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE)
        viewer = await pw.chromium.launch(executable_path=os.getenv("LIVE_CHROMIUM"),chromium_sandbox=True)
        ui = await viewer.new_page(viewport={"width":1440,"height":1000})
        async def rpc(method, **params):
            msg = {"id":1,"jsonrpc":"2.0","method":method,"params":params}
            proc.stdin.write(json.dumps(msg).encode()+b"\n")
            await proc.stdin.drain()
            reply = json.loads(await asyncio.wait_for(proc.stdout.readline(), 10))
            return reply["result"]

        async def call(operation, **args):
            result = await rpc("tools/call", name=operation, arguments=args)
            return json.loads(result["content"][0]["text"])

        async def control(label):
            view = await call("look")
            [item] = [x for x in view["controls"] if x["name"]==label]
            return dict(ref=item["ref"],name=label)
        try:
            init = await rpc("initialize",protocolVersion="2024-11-05")
            case.assertEqual(init["protocolVersion"],"2024-11-05")
            proc.stdin.write(b'{"jsonrpc":"2.0","method":"notifications/initialized"}\n')
            case.assertEqual(len((await rpc("tools/list"))["tools"]),len(TOOLS))
            case.assertIn("error",await call("look"))
            await ui.goto(url+"/#"+owner)
            ui.set_default_timeout(6000)
            await ui.wait_for_selector("#screen:visible")
            case.assertFalse(owner in ui.url)
            await ui.get_by_text("Play demo",exact=True).click()
            await ui.get_by_text("Demo ready for your review",exact=True).wait_for(timeout=12000)
            case.assertEqual(await live.page.locator("#person").input_value(),"Irfan")
            case.assertEqual((await call("status"))["control"],"owner")
            print("PASS one-click demo with owner handoff")
            await ui.get_by_text("Allow Orion",exact=True).click()
            await ui.get_by_text("Take control",exact=True).wait_for()
            mode = "visible" if os.getenv("LIVE_VISIBLE") == "1" else "headless"
            status = await call("status")
            case.assertEqual(status["control"], "orion")
            case.assertEqual(status["mode"], mode)
            case.assertIn("Desktop" if mode == "visible" else "Headless", await ui.locator("#mode").inner_text())
            other = "visible" if mode == "headless" else "headless"
            case.assertIn("Mode mismatch", (await call("look", require_mode=other))["error"])
            await call("open", url=DEMO + "/", require_mode=mode)
            case.assertTrue((await call("type",**await control("Display name"),text="Irfan বাংলা",
                                       require_mode=mode))["verified"])
            case.assertTrue((await call("type",**await control("Contact email"),text="test@example.org"))["verified"])
            case.assertTrue((await call("select",**await control("Session"),label="Afternoon"))["verified"])
            clicked = await call("click", **await control("Review details"), require_mode=mode,
                                 expect_text="Ready for review · Afternoon")
            case.assertTrue(clicked["dispatched"] and clicked["verified"])
            case.assertTrue((await call("wait_text",text="Ready for review"))["visible"])
            await ui.wait_for_timeout(750)
            await ui.wait_for_selector("#screen:visible")
            if os.environ.get("LIVE_PREVIEW"):
                await ui.screenshot(path=os.environ["LIVE_PREVIEW"])
            await call("handoff")
            await ui.get_by_text("Allow Orion",exact=True).wait_for()
            case.assertIn("error",await call("look"))
            await ui.wait_for_timeout(450)
            box = await live.page.locator("#person").bounding_box()
            frame = await ui.locator("#screen").bounding_box()
            await ui.mouse.click(frame["x"]+(box["x"]+20)*frame["width"]/1280,
                                 frame["y"]+(box["y"]+20)*frame["height"]/720)
            await ui.keyboard.press("Control+a")
            await ui.keyboard.type("Owner")
            await live.page.wait_for_function("document.querySelector('#person').value==='Owner'",timeout=4000)
            await ui.get_by_text("Allow Orion",exact=True).click()
            await ui.get_by_text("Take control",exact=True).wait_for()
            case.assertEqual((await call("status"))["control"],"orion")
            print("PASS HTTP auth, stdio MCP, Unicode, dropdown, click, live frame, manual click/typing and resume")
        finally:
            proc.stdin.close()
            await proc.wait()
            await viewer.close()
            await server.cleanup()


class Integration(unittest.IsolatedAsyncioTestCase):
    async def test_live(self):
        await examine(self)
