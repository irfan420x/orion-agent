"""Run local observations from the Orion root. No provider or Telegram login required."""
import json
from pathlib import Path
import subprocess
import tempfile

root = Path.cwd()
here = Path(__file__).resolve().parent
prior = root / "upgrade/audit/80caf146"
files = {
    "core": prior / "core_test.go.txt",
    "model": prior / "model_test.go.txt",
    "app": here / "app_test.go.txt",
    "messaging": here / "messaging_test.go.txt",
}
if not (root / "go.mod").exists() or not all(p.is_file() for p in files.values()):
    raise SystemExit("Run from the Orion root with both audit directories present.")
with tempfile.TemporaryDirectory() as tmp:
    overlay = Path(tmp) / "probe.json"
    changes = {str(root / "internal" / name / "review_external_test.go"): str(source)
               for name, source in files.items()}
    overlay.write_text(json.dumps({"Replace": changes}))
    subprocess.run(["go", "test", "-overlay=" + str(overlay), "-count=1", "-v",
                    "-run", "^TestReview(Routing|Journal|ModelQuality|CacheRoundTrip|Rendering)$",
                    *["./internal/" + name for name in files]], check=True)
