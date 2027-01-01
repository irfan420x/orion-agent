"""Run from a clean Orion checkout with Go on PATH. Does not modify tracked sources."""
from pathlib import Path
import json
import subprocess
import tempfile

here = Path(__file__).resolve().parent
root = Path.cwd()
if not (root / "internal/core/agent.go").is_file():
    raise SystemExit("Run this script from the root of an Orion checkout.")
with tempfile.TemporaryDirectory() as temp:
    overlay = Path(temp) / "probe.json"
    changes = {str(root / "internal" / name / "review_external_test.go"): str(here / (name + "_test.go.txt"))
               for name in ("core", "model", "app")}
    overlay.write_text(json.dumps({"Replace": changes}))
    subprocess.run(["go", "test", "-overlay=" + str(overlay), "-count=1", "-v",
                    "-run", "^TestReview(Routing|Journal|ModelQuality|CacheCoverage)$", "./internal/core", "./internal/model", "./internal/app"], check=True)
