#!/usr/bin/env python3
"""Orion AT-SPI set-text helper (atspiact308, vendored).

Reads ONE JSON request on stdin: {"role": ..., "name": ...,
"text": ...}. The text travels on stdin, never argv (argv is
world-readable via /proc). Walks the AT-SPI desktop tree for
SHOWING elements matching role+name exactly:

  - 0 or >1 matches: exit 2, reason on stderr verbatim
    (fail-fast; an ambiguous field is never guessed).
  - password-text role or one-time-code-named editable:
    exit 2 (credential fields are never set, defence in depth
    behind the Go-side refusal).
  - no EditableText interface: exit 2.
  - otherwise set_text_contents, then read back via the Text
    interface and compare INSIDE this helper. The read-back
    text never leaves the process: stdout is one JSON verdict
    {"verified": bool, "set_runes": N, "readback_runes": M,
     "reason": "..."} — verified only on exact read-back
    match. The set call's own return is a hint, never proof.

Bounds: depth/node caps mirror the ground helper. On any
unexpected failure: exit non-zero, error on stderr, no JSON.
"""
import json
import re
import sys


MAX_DEPTH = 12
MAX_NODES = 4000
NAME_CAP = 256

OTP_PHRASES = ("one-time", "one time", "verification code",
               "authentication code", "authenticator code")


def otp_field_name(name):
    lower = name.strip().lower()
    if not lower:
        return False
    for phrase in OTP_PHRASES:
        if phrase in lower:
            return True
    words = re.split(r"[^0-9a-z]+", lower)
    return "otp" in words or "2fa" in words


def fail(reason):
    print(reason, file=sys.stderr)
    sys.exit(2)


def main():
    try:
        req = json.load(sys.stdin)
        role = req["role"]
        name = req["name"]
        text = req["text"]
    except Exception as e:
        fail("set-text helper: bad request on stdin: %s" % e)
    if role.strip().lower() == "password text":
        fail("refusing to set text on a credential field "
             "(password text role)")
    if otp_field_name(name):
        fail("refusing to set text on a credential field "
             "(one-time-code name)")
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
        fail("set-text helper: get_desktop_count failed: %s" % e)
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
        fail("set-text helper: matched element vanished: %s" % e)
    if live_role.strip().lower() == "password text" \
            or otp_field_name(live_name):
        fail("refusing to set text on a credential field "
             "(live role/name check)")
    try:
        editable = acc.get_editable_text_iface()
    except Exception as e:
        fail("set-text helper: editable-text query failed: %s" % e)
    if editable is None:
        fail('element %s "%s" has no EditableText interface'
             % (role, name))
    try:
        editable.set_text_contents(text)
    except Exception as e:
        fail("set-text helper: set_text_contents failed: %s" % e)
    # Read back and compare here; the value never leaves.
    try:
        text_iface = acc.get_text_iface()
        if text_iface is None:
            fail('element %s "%s" has no Text interface to '
                 'verify the set' % (role, name))
        count = text_iface.get_character_count()
        readback = text_iface.get_text(0, count) or ""
    except SystemExit:
        raise
    except Exception as e:
        fail("set-text helper: read-back failed: %s" % e)
    verified = readback == text
    verdict = {"verified": verified,
               "set_runes": len(text),
               "readback_runes": len(readback)}
    if not verified:
        verdict["reason"] = (
            "read-back mismatch: set %d runes, field holds "
            "%d runes" % (len(text), len(readback)))
    print(json.dumps(verdict))


if __name__ == "__main__":
    main()
