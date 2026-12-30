"""Local regressions for reused DOM nodes, frames and owner takeover."""
import asyncio
import os
import unittest

from playwright.async_api import async_playwright
from engine import DEMO, Live


class LiveRegressions(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        pw = await async_playwright().start()
        self.addAsyncCleanup(pw.stop)
        self.live = Live({DEMO}, demo=True)
        await self.live.start(pw, os.getenv("LIVE_CHROMIUM"), os.getenv("LIVE_VISIBLE") == "1")
        self.addAsyncCleanup(self.live.close)
        await self.live.human({"op": "resume"})
        self.page = self.live.page
        self.agent = self.live.agent

    async def target(self, name):
        view = await self.agent("look", {})
        row, = [item for item in view["controls"] if item["name"] == name]
        return {"ref": row["ref"], "name": name}

    async def test_context_guards(self):
        await self.page.set_content("""<article><span>Item A</span>
            <button onclick="window.opened=true">Details</button></article>
            <input aria-label="City">""")
        ref = await self.target("Details")
        await self.page.locator("span").evaluate("s=>s.textContent='Item B'")
        with self.assertRaisesRegex(ValueError, "changed"):
            await self.agent("click", ref)
        self.assertFalse(await self.page.evaluate("window.opened"))
        ref = await self.target("City")
        await self.page.locator("input").fill("Autofilled")
        with self.assertRaisesRegex(ValueError, "changed"):
            await self.agent("type", {**ref, "text":"Dhaka"})
        self.assertEqual(await self.page.locator("input").input_value(), "Autofilled")
        await self.page.set_content("""<input aria-label="City" oninput="setTimeout(()=>this.value='',700)">""")
        with self.assertRaisesRegex(ValueError, "Readback"):
            await self.agent("type", {**await self.target("City"), "text":"Dhaka"})

    async def test_keyboard_mode(self):
        await self.page.set_content("""<input name="Search" onkeydown="window.keys.push(event.key)">
            <input name="Other"><script>window.keys=[]</script>""")
        args = {"keyboard": True, "text": "abc"}
        await self.agent("type", {**await self.target("Search"), **args})
        self.assertEqual(await self.page.evaluate("window.keys"), list("abc"))
        await self.page.evaluate("""document.querySelector('input').oninput=()=>{
            document.querySelector('[name=Other]').focus()}""")
        with self.assertRaisesRegex(ValueError, "Partial input"):
            await self.agent("type", {**await self.target("Search"), **args})
        self.assertEqual(await self.page.locator("input").evaluate_all("els=>els.map(e=>e.value)"), ["a",""])

    async def test_scoped_controls(self):
        await self.page.set_content("""<iframe srcdoc="<button onclick='parent.frameHits++'>Frame</button>"></iframe>
            <section></section><script>window.frameHits=0;window.down=0;window.hits=0;
            document.querySelector("section").attachShadow({mode:"open"}).innerHTML =
            '<button onpointerdown="window.down++" onclick="window.hits++">Shadow</button>'</script>""")
        await self.agent("click", await self.target("Frame"))
        await self.agent("click", {**await self.target("Shadow"), "pointer":True})
        self.assertEqual(await self.page.evaluate("[window.frameHits,window.down,window.hits]"), [1,1,1])

    async def test_waits(self):
        await self.page.set_content("<div hidden>Ready</div><div>Ready</div>")
        self.assertTrue((await self.agent("wait_text", {"text":"Ready"}))["visible"])
        pending = asyncio.create_task(self.agent("wait_text", {"text":"Done"}))
        await asyncio.sleep(0.1)
        popup = await self.live.ctx.new_page()
        self.assertIs(self.live.page, self.page)
        await self.live.switch(next(k for k,p in self.live.pages.items() if p is popup))
        await self.page.set_content("<div>Done</div>")
        with self.assertRaisesRegex(ValueError, "Context changed"):
            await pending
        await popup.close()
        pending = asyncio.create_task(self.agent("wait_text", {"text":"Missing"}))
        await asyncio.sleep(0.1)
        await asyncio.wait_for(self.live.human({"op":"take"}), 0.5)
        with self.assertRaisesRegex(ValueError, "Context changed"):
            await pending
        self.assertTrue(self.live.owner)

    async def test_reused_option_and_button(self):
        await self.page.set_content("""
            <select aria-label="City" onchange="window.changed=true">
              <option value="a">A</option><option value="b">B</option>
            </select><button value="one" onclick="window.hit=true">Details</button>""")
        choice = await self.target("City")
        await self.page.evaluate("document.querySelectorAll('option')[1].value='wrong'")
        with self.assertRaisesRegex(ValueError, "changed"):
            await self.agent("select", {**choice, "label": "B"})
        self.assertFalse(await self.page.evaluate("window.changed"))
        button = await self.target("Details")
        await self.page.evaluate("document.querySelector('button').value='two'")
        with self.assertRaisesRegex(ValueError, "changed"):
            await self.agent("click", button)
        self.assertFalse(await self.page.evaluate("window.hit"))

    async def test_keydown_repurposes_input(self):
        await self.page.set_content("""<input name="Search" onkeydown="this.type='password'"
            onbeforeinput="window.received=true">""")
        with self.assertRaises(ValueError):
            await self.agent("type", {**await self.target("Search"), "text":"a", "keyboard":True})
        self.assertFalse(await self.page.evaluate("window.received"))
        self.assertEqual(await self.page.locator("input").input_value(), "")

    async def test_take_during_preflight(self):
        await self.page.set_content("""<button onclick="window.hits++">Next</button>
            <script>window.hits=0; window.requestAnimationFrame = f => {
                window.preparing=true; return setTimeout(f, 180);
            }</script>""")
        action = asyncio.create_task(self.agent("click", await self.target("Next")))
        await self.page.wait_for_function("window.preparing", polling=10)
        await self.live.human({"op":"take"})
        with self.assertRaises(ValueError):
            await action
        await asyncio.sleep(0.45)
        self.assertEqual(await self.page.evaluate("window.hits"), 0)


    async def test_mode_and_click_evidence(self):
        mode = "visible" if os.getenv("LIVE_VISIBLE") == "1" else "headless"
        status = await self.agent("status", {})
        self.assertEqual(status["mode"], mode)
        await self.page.set_content("""<button onclick="window.hits++;
            setTimeout(()=>document.querySelector('p').textContent='Draft saved',100)">Save</button>
            <p>Draft ready</p><script>window.hits=0</script>""")
        target = await self.target("Save")
        other = "visible" if mode == "headless" else "headless"
        with self.assertRaisesRegex(ValueError, "Mode mismatch"):
            await self.agent("click", {**target, "require_mode":other})
        with self.assertRaisesRegex(ValueError, "already visible"):
            await self.agent("click", {**target, "expect_text":"Draft ready"})
        self.assertEqual(await self.page.evaluate("window.hits"), 0)
        result = await self.agent("click", {**await self.target("Save"),
            "require_mode":mode, "expect_text":"Draft saved"})
        self.assertTrue(result["verified"])
        self.assertEqual(result["tab"], status["tab"])
        self.assertEqual(await self.page.evaluate("window.hits"), 1)
        result = await self.agent("click", await self.target("Save"))
        self.assertFalse(result["verified"])
        self.assertEqual(await self.page.evaluate("window.hits"), 2)

    async def test_unknown_click_never_repeats(self):
        await self.page.set_content("""<button onclick="window.hits++;this.nextElementSibling.textContent='Not saved'">Next</button>
            <p></p><script>window.hits=0</script>""")
        target = await self.target("Next")
        with self.assertRaisesRegex(ValueError, "Outcome unverified"):
            await self.agent("click", {**target, "expect_text":"saved"})
        with self.assertRaisesRegex(ValueError, "Stale"):
            await self.agent("click", target)
        self.assertEqual(await self.page.evaluate("window.hits"), 1)
