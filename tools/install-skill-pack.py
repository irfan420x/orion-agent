"""Install a pinned, self-contained Orion skill pack. Never run pack scripts."""
import argparse
import hashlib
import io
import json
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile

PIN = "612f9c786c2cc50f502fb0da2cf013061ced1c4b"
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("repo", type=Path)
parser.add_argument("--data-dir", type=Path, default=Path.home() / ".orion")
parser.add_argument("--generate-index", action="store_true", help="maintainers only, regenerate Go embed instead of installing")
args = parser.parse_args()
target = args.data_dir.resolve() / "skills" / "orion-agent-skills"
index = Path(__file__).resolve().parents[1] / "internal/skills/catalog.json"
archive = subprocess.check_output(["git", "--no-replace-objects", "-C", args.repo, "archive", PIN])
if not args.generate_index:
    target.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    if target.parent.is_symlink():
        raise SystemExit("Refusing symlinked skills directory")
with tempfile.TemporaryDirectory(dir=None if args.generate_index else target.parent) as tmp:
    stage = Path(tmp) / "pack"
    with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
        if any(not (item.isfile() or item.isdir()) for item in tar):
            raise SystemExit("Unsupported archive entry")
        tar.extractall(stage, filter="data")
    groups = json.loads((stage / "packs.json").read_text())
    entries = {}
    for path in sorted(stage.glob("*/SKILL.md")):
        raw = path.read_bytes()
        name = path.parent.name
        lines = raw.decode().splitlines()
        if not re.fullmatch("[a-z0-9-]+", name) or lines[:2] != ["---", "name: " + name] or lines[3] != "---":
            raise SystemExit(f"Invalid header in {name}")
        entries[name] = dict(description=json.loads(lines[2].removeprefix("description: ")),
                             groups=" ".join(k for k, v in groups.items() if name in v),
                             digest=hashlib.sha256(raw).hexdigest())
    if set(entries) != set().union(*groups.values()) or len(entries) != 53:
        raise SystemExit("Incomplete pack")
    data = json.dumps(entries, indent=2) + "\n"
    if args.generate_index:
        index.write_text(data)
    elif index.read_text() != data:
        raise SystemExit("Catalog mismatch")
    elif target.exists() or target.is_symlink():
        raise SystemExit(f"Already present, refusing to replace {target}")
    else:
        stage.rename(target)
        print(len(entries), "skills installed at", target)
