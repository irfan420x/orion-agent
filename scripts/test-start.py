"""Run an end-to-end chat on a disposable CI machine with port 11434 free."""

import json
import os
from pathlib import Path
import subprocess
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from tempfile import TemporaryDirectory
from threading import Thread

ROOT = Path(__file__).resolve().parents[1]
WINDOWS = os.name == "nt"
PROMPT = "উত্তর বাংলায় দাও"
ANSWER = "অরিয়ন প্রস্তুত"
MODEL = "fixture:local"
calls = []


class Ollama(BaseHTTPRequestHandler):
    def reply(self, obj):
        data = json.dumps(obj, ensure_ascii=False).encode("utf-8") + b"\n"
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        self.reply({"models": [{"name": MODEL}]})

    def do_POST(self):
        data = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path == "/api/show":
            self.reply({"model_info": {"llama.context_length": 32768}})
            return
        if self.path != "/api/chat":
            self.send_error(404)
            return
        calls.append((data["model"], data["messages"][-1]["content"], self.headers.get("Authorization")))
        self.reply({"message": {"role": "assistant", "content": ANSWER}, "done": True})


def main():
    launcher = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else ROOT / ("start.ps1" if WINDOWS else "start.sh")
    cmd = ["pwsh", "-NoProfile", "-File", str(launcher)] if WINDOWS else ["bash", str(launcher)]
    with TemporaryDirectory(prefix="Orion test ") as tmp:
        env = {k: v for k, v in os.environ.items() if not k.upper().startswith("ORION_")}
        env.update(HOME=tmp, USERPROFILE=tmp, LOCALAPPDATA=str(Path(tmp, "Local AppData")),
                   NO_PROXY="127.0.0.1,localhost", ORION_MODEL=MODEL, ORION_API_KEY="fixture-only")
        # No production key or user profile is used for this journey.
        def run(option, payload="", expected=True):
            result = subprocess.run(cmd + [option], cwd=tmp, input=payload, env=env,
                                    capture_output=True, encoding="utf-8", errors="replace", timeout=600)
            output = result.stdout + result.stderr
            if "fixture-only" in output or (result.returncode == 0) != expected:
                raise RuntimeError(output[-2000:].replace("fixture-only", "[redacted]"))
            return output

        with ThreadingHTTPServer(("127.0.0.1", 11434), Ollama) as server:
            Thread(target=server.serve_forever, daemon=True).start()
            try:
                if "Offline check passed" not in run("-Check" if WINDOWS else "--check"):
                    raise RuntimeError("offline build check missing")
                if calls:
                    raise RuntimeError("offline check called the model")
                config = Path(tmp, ".orion", "config.json")
                config.parent.mkdir(mode=0o700, exist_ok=True)
                original = b'{"default_provider":"ollama","price_refresh":false}\n'
                config.write_bytes(original)
                # A pinned model and free routing must never be combined.
                failure = run("-Free" if WINDOWS else "--free", expected=False)
                if "ORION_MODEL" not in failure:
                    raise RuntimeError("expected a model conflict")
                for _ in range(2):
                    reply = run("-Ollama" if WINDOWS else "--ollama", PROMPT + "\n/quit\n")
                    if ANSWER not in reply:
                        raise RuntimeError("chat failed: " + reply[-1400:])
                    if config.read_bytes() != original:
                        raise RuntimeError("existing config changed")
                if len(calls) != 2 or any(m != MODEL or PROMPT not in p or auth for m, p, auth in calls):
                    raise RuntimeError("unexpected model, prompt, authorization header or request count")
            finally:
                server.shutdown()
    print("PASS: build, invalid routing, two Unicode chats, local credential isolation, config preserved")


if __name__ == "__main__":
    main()
