"""Offline end-to-end smoke test against a built Orion CLI, with temporary HOME."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

cli, repo = map(Path, sys.argv[1:])
installer = Path(__file__).with_name("install-skill-pack.py")
catalog = json.loads((installer.parents[1] / "internal/skills/catalog.json").read_text())
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp) / ".orion"
    subprocess.run([sys.executable, installer, repo, "--data-dir", root], check=True)
    def run(*args):
        result = subprocess.run([cli.resolve(), *args], env={"HOME": tmp, "PATH": os.environ["PATH"]},
                                text=True, capture_output=True, timeout=20, check=True)
        return result.stdout
    def skill(**args):
        return run("tools", "exec", "skill", json.dumps(args))
    rows = run("skills").splitlines()
    assert {row.split()[0] for row in rows if "[pack]" in row} == set(catalog)
    names = set()
    for offset in range(0, len(rows), 6):
        page = skill(action="list", name="*", offset=offset)
        assert "BEGIN SKILL" not in page
        names.update(line.split('"')[1] for line in page.splitlines() if line.startswith('"'))
    assert len(names) == len(rows)
    for name in catalog:
        data = skill(name=name)
        assert data.count("BEGIN SKILL") == 1 and f'name: {name}\n' in data and "END SKILL" in data
    for group in set(word for x in catalog.values() for word in x["groups"].split()):
        hits = skill(action="search", name=group)
        assert "BEGIN SKILL" not in hits and not hits.startswith("0 matches")
    assert "android-compose-developer" in skill(action="search", name="অ্যান্ড্রয়েড compose")
    assert skill(action="search", name="unknown999").startswith("0 matches")
    file = root / "skills/orion-agent-skills/android-compose-developer/SKILL.md"
    file.write_text(file.read_text() + "\nchanged\n")
    assert "[pack]" not in run("skills")
    print("Verified", len(rows), "discoverable skills,", len(catalog), "pack invocations, groups, Bengali search and tamper rejection")
