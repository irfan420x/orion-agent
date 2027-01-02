"""Run an end-to-end chat on a disposable CI machine with port 11434 free."""

import argparse
import json
import os
from pathlib import Path
import subprocess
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


def verify_source(home):
    """Compare the actual download with a clean checkout, including embedded assets."""
    cache = home / ("Local AppData/OrionStart" if WINDOWS else ".local/share/orion-start")
    entry = "start.ps1" if WINDOWS else "start.sh"
    releases = [p for p in cache.iterdir() if (p / entry).is_file()]
    if len(releases) != 1:
        raise RuntimeError(f"expected one installed source tree, found {len(releases)}")
    release = releases[0]

    def paths(root):
        files = {"go.mod", "start.sh", "start.ps1", "scripts/windows-preview.ps1"}
        for name in ("internal", "cmd", "addons/orion-live"):
            files.update(p.relative_to(root).as_posix() for p in (root / name).rglob("*")
                         if p.is_file() and "__pycache__" not in p.parts)
        return files

    def read(path):
        return path.read_bytes().replace(b"\r\n", b"\n")

    expected, actual = paths(ROOT), paths(release)
    changed = expected ^ actual
    changed.update(p for p in expected & actual if read(ROOT / p) != read(release / p))
    if changed:
        raise RuntimeError(f"download {release.name} differs in {len(changed)} files: "
                           + ", ".join(sorted(changed)[:10]))
    print(f"PASS: downloaded {release.name} matches {len(expected)} checkout files")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("launcher", type=Path, nargs="?", default=ROOT / ("start.ps1" if WINDOWS else "start.sh"))
    parser.add_argument("--verify-source", action="store_true", help="compare downloaded runtime to this clean checkout")
    args = parser.parse_args()
    launcher = args.launcher.resolve()
    if args.verify_source and launcher.name not in {"get.sh", "get.ps1"}:
        parser.error("--verify-source requires a download launcher")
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
                if args.verify_source:
                    verify_source(Path(tmp))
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
        if not WINDOWS and (args.verify_source or launcher.name == "start.sh"):
            # The default port is closed now. An explicit --ollama selection
            # should still honor the configured provider's custom endpoint.
            with ThreadingHTTPServer(("127.0.0.1", 0), Ollama) as custom:
                Thread(target=custom.serve_forever, daemon=True).start()
                try:
                    endpoint = f"http://127.0.0.1:{custom.server_port}"
                    config.write_text(json.dumps({
                        "default_provider": "ollama", "price_refresh": False,
                        "providers": {"ollama": {"name": "ollama", "model": MODEL, "base_url": endpoint}}
                    }))
                    before = config.read_bytes()
                    reply = run("--ollama", PROMPT + "\n/quit\n")
                    if ANSWER not in reply or len(calls) != 3 or calls[-1][2] or config.read_bytes() != before:
                        raise RuntimeError("custom Ollama endpoint was not preserved")
                finally:
                    custom.shutdown()
            print("PASS: custom Ollama endpoint")
    print("PASS: build, invalid routing, two Unicode chats, local credential isolation, config preserved")


if __name__ == "__main__":
    main()
