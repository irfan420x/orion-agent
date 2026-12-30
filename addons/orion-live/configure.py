"""Install only the standard library adapter into Orion's dedicated MCP work directory."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import secrets
import stat
import tempfile

HERE = Path(__file__).resolve().parent


def private_dir(path):
    if path.is_symlink():
        raise ValueError("Refusing a linked directory")
    path.mkdir(parents=True, exist_ok=True, mode=0o700)
    info = path.stat()
    if info.st_uid != os.getuid() or info.st_mode & 0o022:
        raise ValueError("Use an owner-controlled Orion directory")


def read_config(path):
    if path.is_symlink():
        raise ValueError("Refusing a linked mcp.json")
    if not path.exists():
        return {}, b""
    st = path.stat()
    if not stat.S_ISREG(st.st_mode) or st.st_size > 1048576 or st.st_uid != os.getuid():
        raise ValueError("Check mcp.json type, owner and size")
    raw = path.read_bytes()

    def unique(pairs):
        if len(dict(pairs)) != len(pairs):
            raise ValueError("Duplicate key in mcp.json")
        return dict(pairs)

    data = json.loads(raw.strip() or b"{}", object_pairs_hook=unique)
    if not isinstance(data, dict) or not isinstance(data.get("mcpServers", {}), dict):
        raise ValueError("Invalid mcp.json")
    return data, raw


def atomic(path, data):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        f.write(data)
        f.flush()
        os.fsync(f.fileno())
    try:
        os.replace(f.name, path)
    finally:
        Path(f.name).unlink(missing_ok=True)


def install(root):
    private_dir(root)
    config = root / "mcp.json"
    data, old = read_config(config)
    servers = data.setdefault("mcpServers", {})
    if "live" in servers:
        raise ValueError("Existing live entry preserved. Review mcp.json before reinstalling.")
    private_dir(root / "sandbox-mcp-live")
    work = root / "sandbox-mcp-live/work"
    private_dir(work)
    bridge = work / "orion_live.py"
    if bridge.exists() or bridge.is_symlink():
        raise ValueError("Existing bridge preserved")
    servers["live"] = {"command": "/usr/bin/python3", "args": ["-I", "-B", "-S", "/work/orion_live.py"],
                       "env": {"LIVE_AGENT_KEY": secrets.token_urlsafe(32)}, "sandbox": True}
    payload = (json.dumps(data, indent=2) + "\n").encode()
    if len(payload) > 1048576:
        raise ValueError("Updated config would exceed Orion's size limit")
    if config.exists():
        backup = root / ("mcp.json.pre-live-" + secrets.token_hex(4))
        atomic(backup, old)
        print("Private backup", backup)
    atomic(bridge, (HERE / "bridge.py").read_bytes())
    try:
        if read_config(config)[1] != old:
            raise ValueError("mcp.json changed during setup. Retry with Orion stopped.")
        atomic(config, payload)
    except Exception:
        bridge.unlink(missing_ok=True)
        raise
    print("Installed mcp__live__ tools. Restart Orion to discover them.")


def upgrade(root):
    """Replace only the known original adapter. Preserve keys and local edits."""
    private_dir(root)
    cfg, _ = read_config(root / "mcp.json")
    entry = cfg.get("mcpServers", {}).get("live")
    if (not isinstance(entry, dict) or entry.get("sandbox") is not True
            or entry.get("command") != "/usr/bin/python3"
            or entry.get("args") != ["-I", "-B", "-S", "/work/orion_live.py"]):
        raise ValueError("Expected a standard Orion Live installation")
    parent = root / "sandbox-mcp-live"
    private_dir(parent)
    work = parent / "work"
    private_dir(work)
    target = work / "orion_live.py"
    st = target.lstat()
    if not stat.S_ISREG(st.st_mode) or st.st_size > 1048576 or st.st_uid != os.getuid():
        raise ValueError("Expected an owner-controlled adapter file")
    old = target.read_bytes()
    current = (HERE / "bridge.py").read_bytes()
    if old == current:
        print("Adapter already current.")
        return
    if hashlib.sha256(old).hexdigest() not in {
        "b17bd5bf054496ad54286825ad20de4b899bc6b04fb4089a95777fc9bfd27cb2",
        "68a37ece1058b355db049761c400559f5090cc251dd3a0d9dec560ec9e2c642d",
    }:
        raise ValueError("Locally modified or unknown adapter preserved. Review it before upgrading.")
    atomic(root / ("orion_live.py.pre-upgrade-" + secrets.token_hex(6)), old)
    atomic(target, current)
    print("Updated the Live adapter. Restart Orion and the browser process.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--data-dir", type=Path, default=Path.home()/".orion")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--install", action="store_true")
    mode.add_argument("--upgrade", action="store_true")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        (upgrade if args.upgrade else install)(args.data_dir.expanduser())
    except (ValueError, OSError) as exc:
        parser.error(str(exc))
