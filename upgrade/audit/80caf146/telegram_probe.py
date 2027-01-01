"""Replay the stale poll schedule on a local fake. Run from an Orion checkout."""
import json
from pathlib import Path
import subprocess
import tempfile

source = Path("internal/messaging/telegram_stream.go").resolve()
code = source.read_text()
start = 'markInFlight := func(id int64) bool {'
assert code.count(start) == 1
# Delay the second claim for update 2 until its previous handler has completed.
# Do not mutate the dispatch maps or the test condition.
delayed = code.replace(start, start + '''
        if id == 2 {
            confirmMu.Lock()
            running := inFlight[id]
            confirmMu.Unlock()
            if running {
                deadline := time.Now().Add(3*time.Second)
                for !isDecided(id) && time.Now().Before(deadline) {
                    time.Sleep(time.Millisecond)
                }
            }
        }
''')
condition = 'if inFlight[id] {'
assert delayed.count(condition) == 1
with tempfile.TemporaryDirectory() as d:
    folder = Path(d)
    path = folder / "telegram_stream.go"
    overlay = folder / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(source): str(path)}}))
    for tag, text in [("existing", delayed), ("atomic", delayed.replace(condition, "if decided[id] || inFlight[id] {"))]:
        path.write_text(text)
        p = subprocess.run(["go", "test", "-overlay="+str(overlay), "-count=5",
                            "-run", "^TestBusyInterruptCancelsRunningTurn$", "-v", "./internal/messaging"],
                           capture_output=True, text=True, timeout=180)
        print(tag, p.returncode, p.stdout, p.stderr, flush=True)
