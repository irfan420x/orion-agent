#!/usr/bin/env python3
"""Orion AT-SPI click helper (atspiclick560, vendored).

Reads ONE JSON request on stdin: {"role": ..., "name": ...,
"clicks": 1|2}. Walks the AT-SPI desktop tree for SHOWING
elements matching role+name exactly — the same fail-fast
contract as the set-text helper (atspiact308):

  - 0 or >1 matches: exit 2, reason on stderr verbatim
    (an ambiguous element is never guessed).
  - no Action interface, or no click/press/activate action on
    it: exit 2 naming the actions the element does offer.
  - otherwise do_action on the click action, `clicks` times.
    do_action returning False is a failure (exit 2), never a
    silent success. Its True is a hint the action was
    dispatched, NOT proof of the effect — the Go side reports
    click_verified=false and tells the model to verify.

This is the click path where no KWin cursor oracle exists
(GNOME Wayland): the compositor never exposes a cursor
position to clients there, but AT-SPI Action actuates the
element directly, no cursor, no ydotool daemon.

Stdout on success is one JSON verdict {"acted": true,
"action": <name>, "clicks": N}. Bounds mirror the set-text
helper. On any unexpected failure: exit non-zero, error on
stderr, no JSON.
"""
import json
import sys
import time


MAX_DEPTH = 12
MAX_NODES = 4000
NAME_CAP = 256
# Preference order: a real click beats press beats activate.
CLICK_ACTIONS = ("click", "press", "activate")


def fail(reason):
    print(reason, file=sys.stderr)
    sys.exit(2)


def main():
    try:
        req = json.load(sys.stdin)
        role = req["role"]
        name = req["name"]
        clicks = int(req.get("clicks") or 1)
    except Exception as e:
        fail("click helper: bad request on stdin: %s" % e)
    if clicks < 1 or clicks > 2:
        fail("click helper: clicks must be 1 or 2, got %d" % clicks)
    try:
        import gi
        gi.require_version('Atspi', '2.0')
        from gi.repository import Atspi
    except Exception as e:
        fail("AT-SPI unavailable: cannot import gi.Atspi: %s" % e)
    Atspi.init()
    matches = []
    walked = [0]

    def walk(acc, depth):
        if walked[0] >= MAX_NODES or depth > MAX_DEPTH:
            return
        walked[0] += 1
        try:
            acc_role = acc.get_role_name() or ""
            acc_name = (acc.get_name() or "")[:NAME_CAP]
        except Exception:
            acc_role, acc_name = "", ""
        if acc_role == role and acc_name == name:
            showing = None
            try:
                ss = acc.get_state_set()
                showing = bool(ss) and ss.contains(
                    Atspi.StateType.SHOWING)
            except Exception:
                showing = None
            if showing is not False:
                matches.append(acc)
        try:
            n = acc.get_child_count()
        except Exception:
            return
        for i in range(n):
            try:
                child = acc.get_child_at_index(i)
            except Exception:
                continue
            if child is not None:
                walk(child, depth + 1)

    try:
        n_desks = Atspi.get_desktop_count()
    except Exception as e:
        fail("click helper: get_desktop_count failed: %s" % e)
    for d in range(n_desks):
        try:
            desk = Atspi.get_desktop(d)
            walk(desk, 0)
        except SystemExit:
            raise
        except Exception:
            continue
    if len(matches) != 1:
        fail('no showing element matches %s "%s" (%d found)'
             % (role, name, len(matches))
             if not matches else
             'ambiguous: %d showing elements match %s "%s"'
             % (len(matches), role, name))
    acc = matches[0]
    # Re-check the matched node's own role/name: the tree may
    # have changed between walk and act.
    try:
        live_role = acc.get_role_name() or ""
        live_name = (acc.get_name() or "")[:NAME_CAP]
    except Exception as e:
        fail("click helper: matched element vanished: %s" % e)
    if live_role != role or live_name != name:
        fail('click helper: element changed since the walk '
             '(%s "%s" is now %s "%s")'
             % (role, name, live_role, live_name))
    try:
        action = acc.get_action_iface()
    except Exception as e:
        fail("click helper: action query failed: %s" % e)
    if action is None:
        fail('element %s "%s" has no Action interface '
             '(it cannot be clicked via AT-SPI)' % (role, name))
    try:
        n_actions = action.get_n_actions()
        names = []
        for i in range(n_actions):
            try:
                names.append((action.get_action_name(i) or "")
                             .strip().lower())
            except Exception:
                names.append("")
    except Exception as e:
        fail("click helper: cannot list actions: %s" % e)
    chosen = None
    for want in CLICK_ACTIONS:
        if want in names:
            chosen = names.index(want)
            break
    if chosen is None:
        fail('element %s "%s" has no click action (actions: %s)'
             % (role, name,
                ", ".join(n for n in names if n) or "none"))
    for i in range(clicks):
        if i:
            time.sleep(0.15)
        try:
            ok = action.do_action(chosen)
        except Exception as e:
            fail("click helper: do_action(%s) failed: %s"
                 % (names[chosen], e))
        if not ok:
            fail('element %s "%s" refused its %s action '
                 '(do_action returned false)'
                 % (role, name, names[chosen]))
    print(json.dumps({"acted": True,
                      "action": names[chosen],
                      "clicks": clicks}))


if __name__ == "__main__":
    main()
