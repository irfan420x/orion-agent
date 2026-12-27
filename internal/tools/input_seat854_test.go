package tools

// input854 (ChatGPT re-audit 2026-12-22 finding 7): the
// registry schema must match the backend dispatch, and fake
// GNOME / KDE / X11 seats must refuse type/key with zero
// dispatch and a true, title-free reason when the screen is
// sensitive, the window oracle is unavailable, or the focus
// went stale between the safety check and the keystrokes.

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestInputSchemaMatchesBackend854(t *testing.T) {
	def := newInputTool().Definition()
	props, ok := def.Parameters["properties"].(map[string]any)
	if !ok {
		t.Fatalf("definition has no properties map")
	}
	// Properties are exactly the JSON fields the backend
	// parses: no advertised field is ignored, no parsed field
	// is unadvertised.
	var want []string
	typ := reflect.TypeOf(inputArgs{})
	for i := 0; i < typ.NumField(); i++ {
		want = append(want, strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
	}
	var got []string
	for name := range props {
		got = append(got, name)
	}
	sort.Strings(want)
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("schema properties = %v, want exactly inputArgs fields %v", got, want)
	}
	op, _ := props["op"].(map[string]any)
	enum, _ := op["enum"].([]string)
	wantOps := []string{"move", "click", "type", "key", "scroll", "drag", "set_text"}
	if !reflect.DeepEqual(enum, wantOps) {
		t.Errorf("op enum = %v, want dispatch ops %v", enum, wantOps)
	}
	// Field descriptions name every op that consumes them.
	desc := func(field string) string {
		m, _ := props[field].(map[string]any)
		s, _ := m["description"].(string)
		return s
	}
	for field, needles := range map[string][]string{
		"x":           {"move", "click", "scroll"},
		"snapshot_id": {"click", "scroll", "drag", "set_text"},
		"text":        {"type", "set_text"},
	} {
		for _, needle := range needles {
			if !strings.Contains(desc(field), needle) {
				t.Errorf("%s description = %q, want it to name %s", field, desc(field), needle)
			}
		}
	}
}

// seat854Env puts the fake desktop on one seat. DISPLAY stays
// the XWayland/X11 :1 from newFakeInputEnv.
func seat854Env(t *testing.T, seat string) *fakeInputEnv {
	t.Helper()
	env := newFakeInputEnv(t)
	switch seat {
	case "gnome":
		env.setSessionEnv(t, "WAYLAND_DISPLAY", "wayland-1")
		env.setSessionEnv(t, "XDG_CURRENT_DESKTOP", "GNOME")
		env.setSessionEnv(t, "XDG_SESSION_TYPE", "wayland")
	case "kde":
		env.setSessionEnv(t, "WAYLAND_DISPLAY", "wayland-1")
		env.setSessionEnv(t, "XDG_CURRENT_DESKTOP", "KDE")
		env.setSessionEnv(t, "XDG_SESSION_TYPE", "wayland")
	case "x11":
		env.setSessionEnv(t, "WAYLAND_DISPLAY", "")
		env.setSessionEnv(t, "XDG_CURRENT_DESKTOP", "KDE")
		env.setSessionEnv(t, "XDG_SESSION_TYPE", "x11")
	default:
		t.Fatalf("unknown seat %q", seat)
	}
	return env
}

// flipTreeFocus854 makes the AT-SPI tree report Firefox
// focused on the safety-check walk and Kate focused on every
// later walk: the focus moved after the check.
func flipTreeFocus854(env *fakeInputEnv) {
	calls := 0
	env.tool.ground.runHelper = func(ctx context.Context, helperPath string) ([]byte, error) {
		calls++
		if calls == 1 {
			return []byte(benignInputTreeJSON()), nil
		}
		return []byte(`{"windows": [
			{"title": "Kate — notes.txt", "app": "Kate", "role": "frame", "focused": true, "x": 0, "y": 0, "w": 800, "h": 600}],
		"elements": [],
		"focused_window": {"title": "Kate — notes.txt", "app": "Kate"},
		"walked_nodes": 12}`), nil
	}
}

func TestInputSeatMatrixRefusesNoDispatch854(t *testing.T) {
	seats := []string{"gnome", "kde", "x11"}
	ops := []string{
		`{"op": "type", "text": "secret"}`,
		`{"op": "key", "key": "Return"}`,
	}
	conditions := []struct {
		name  string
		setup func(t *testing.T, seat string, env *fakeInputEnv)
		want  map[string]string // seat -> true reason substring
	}{
		{
			name: "sensitive",
			setup: func(t *testing.T, seat string, env *fakeInputEnv) {
				if seat == "kde" {
					// KWin-verified: the sens flag is the signal
					// (xdotool union is skipped, KWin saw all).
					env.kwinWindows = []kwinWindow{
						{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
						{Class: "keepassxc", Active: false, FG: [4]int{100, 129, 800, 600}, CG: [4]int{100, 129, 800, 600}, Sens: "keepass"},
					}
					env.xdotoolTitles = []string{"Firefox"}
				} else {
					// GNOME/X11: sensitive window visible only
					// to xdotool, clean AT-SPI tree.
					env.xdotoolTitles = []string{"Firefox", "Bitwarden — Vault"}
				}
			},
			want: map[string]string{
				"gnome": "password manager",
				"kde":   "password manager",
				"x11":   "password manager",
			},
		},
		{
			name: "oracle-unavailable",
			setup: func(t *testing.T, seat string, env *fakeInputEnv) {
				switch seat {
				case "kde":
					env.oracleErr = true
					env.xdotoolTitles = []string{"Firefox"}
				default:
					env.treeErr = true
					env.xdotoolErr = true
					env.oracleErr = true
				}
			},
			want: map[string]string{
				"gnome": "cannot determine the visible windows",
				"kde":   "KWin window list unavailable",
				"x11":   "cannot determine the visible windows",
			},
		},
		{
			name: "stale-focus",
			setup: func(t *testing.T, seat string, env *fakeInputEnv) {
				if seat == "kde" {
					env.kwinWindows = []kwinWindow{
						{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
						{Class: "kate", Active: false, FG: [4]int{0, 29, 800, 600}, CG: [4]int{0, 29, 800, 600}},
					}
					env.kwinFlipTo = "kate"
					env.xdotoolTitles = []string{"Firefox"}
				} else {
					flipTreeFocus854(env)
					env.xdotoolTitles = []string{"Firefox"}
				}
			},
			want: map[string]string{
				"gnome": "focused window changed",
				"kde":   "focused window changed",
				"x11":   "focused window changed",
			},
		},
	}
	for _, cond := range conditions {
		for _, seat := range seats {
			for _, args := range ops {
				env := seat854Env(t, seat)
				cond.setup(t, seat, env)
				err := env.callErr(t, args)
				if !strings.Contains(err.Error(), cond.want[seat]) {
					t.Errorf("%s/%s %s: err = %v, want true reason containing %q",
						cond.name, seat, args, err, cond.want[seat])
				}
				for _, title := range []string{"Bitwarden", "KeePassXC", "passwords.kdbx", "notes.txt"} {
					if strings.Contains(err.Error(), title) {
						t.Errorf("%s/%s %s: refusal names a window title (%q): %v",
							cond.name, seat, args, title, err)
					}
				}
				if len(env.ydotoolCalls) != 0 {
					t.Errorf("%s/%s %s: %d ydotool calls, want 0 (no dispatch)",
						cond.name, seat, args, len(env.ydotoolCalls))
				}
			}
		}
	}
}
