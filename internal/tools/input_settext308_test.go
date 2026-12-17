package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// atspiact308: set_text op — AT-SPI EditableText set + read-back
// verdict. The helper seam is faked; live AT-SPI is laptop proof.

func registerSetTextSnapshot(role, name string) {
	resetGroundSnapshots()
	groundSnapshots.register("g-set308", 0, time.Now(), []groundElement{
		{ID: 1, Role: role, Name: name, Centre: groundPoint{X: 960, Y: 403}},
	}, nil)
}

func TestInputSetTextVerifiedNoYdotoolNoEcho(t *testing.T) {
	registerSetTextSnapshot("entry", "Search")
	env := newFakeInputEnv(t)
	// No ydotool daemon: AT-SPI path must not need it.
	env.socketExists = false
	env.tool.socketPath = func() (string, error) { return env.socketPath + "-absent", nil }
	var got atspiSetTextRequest
	env.tool.runAtspiSetText = func(ctx context.Context, req atspiSetTextRequest) (atspiSetTextResult, error) {
		got = req
		return atspiSetTextResult{Verified: true, SetRunes: 5, ReadBackRunes: 5}, nil
	}
	res := env.call(t, `{"op":"set_text","snapshot_id":"g-set308","element_id":1,"text":"hello"}`)
	sum := parseInputSummary(t, res)
	if !sum.SetTextVerified {
		t.Errorf("set_text_verified = false, want true (summary %+v)", sum)
	}
	if sum.CharsTyped != 5 {
		t.Errorf("chars_typed = %d, want 5", sum.CharsTyped)
	}
	if strings.Contains(res.Text, "hello") {
		t.Errorf("result echoes the set text: %s", res.Text)
	}
	if len(env.ydotoolCalls) != 0 {
		t.Errorf("ydotool calls = %d, want 0", len(env.ydotoolCalls))
	}
	if got.Role != "entry" || got.Name != "Search" || got.Text != "hello" {
		t.Errorf("helper request = %+v, want entry/Search/hello", got)
	}
}

func TestInputSetTextMismatchIsVerdictNotError(t *testing.T) {
	registerSetTextSnapshot("entry", "Search")
	env := newFakeInputEnv(t)
	env.tool.runAtspiSetText = func(ctx context.Context, req atspiSetTextRequest) (atspiSetTextResult, error) {
		return atspiSetTextResult{Verified: false, SetRunes: 5, ReadBackRunes: 3,
			Reason: "read-back mismatch: set 5 runes, field holds 3 runes"}, nil
	}
	res := env.call(t, `{"op":"set_text","snapshot_id":"g-set308","element_id":1,"text":"hello"}`)
	sum := parseInputSummary(t, res)
	if sum.SetTextVerified {
		t.Errorf("set_text_verified = true on mismatch")
	}
	if !strings.Contains(sum.Warning, "read-back mismatch: set 5 runes, field holds 3 runes") {
		t.Errorf("warning = %q, want helper reason verbatim", sum.Warning)
	}
}

func TestInputSetTextHelperFailureReasonVerbatim(t *testing.T) {
	registerSetTextSnapshot("entry", "Search")
	env := newFakeInputEnv(t)
	env.tool.runAtspiSetText = func(ctx context.Context, req atspiSetTextRequest) (atspiSetTextResult, error) {
		return atspiSetTextResult{}, errors.New("no showing element matches entry \"Search\" (0 found)")
	}
	err := env.callErr(t, `{"op":"set_text","snapshot_id":"g-set308","element_id":1,"text":"hello"}`)
	if !strings.Contains(err.Error(), `no showing element matches entry "Search" (0 found)`) {
		t.Errorf("err = %v, want helper reason verbatim", err)
	}
}

func TestInputSetTextSensitiveScreenRefusedBeforeHelper(t *testing.T) {
	registerSetTextSnapshot("entry", "Search")
	env := newFakeInputEnv(t)
	env.tree = sensitiveInputTreeJSON()
	called := false
	env.tool.runAtspiSetText = func(ctx context.Context, req atspiSetTextRequest) (atspiSetTextResult, error) {
		called = true
		return atspiSetTextResult{Verified: true}, nil
	}
	env.callErr(t, `{"op":"set_text","snapshot_id":"g-set308","element_id":1,"text":"hello"}`)
	if called {
		t.Errorf("helper called on a sensitive screen")
	}
}

func TestInputSetTextPasswordAndOTPRefused(t *testing.T) {
	for _, tc := range []struct{ role, name string }{
		{"password text", "Password"},
		{"entry", "Enter one-time code"},
	} {
		registerSetTextSnapshot(tc.role, tc.name)
		env := newFakeInputEnv(t)
		called := false
		env.tool.runAtspiSetText = func(ctx context.Context, req atspiSetTextRequest) (atspiSetTextResult, error) {
			called = true
			return atspiSetTextResult{Verified: true}, nil
		}
		err := env.callErr(t, `{"op":"set_text","snapshot_id":"g-set308","element_id":1,"text":"hello"}`)
		if called {
			t.Errorf("%s/%s: helper called for a credential field", tc.role, tc.name)
		}
		if !strings.Contains(err.Error(), "credential") {
			t.Errorf("%s/%s: err = %v, want credential refusal", tc.role, tc.name, err)
		}
	}
}

func TestInputSetTextInvalidArgs(t *testing.T) {
	registerSetTextSnapshot("entry", "Search")
	env := newFakeInputEnv(t)
	env.tool.runAtspiSetText = func(ctx context.Context, req atspiSetTextRequest) (atspiSetTextResult, error) {
		t.Errorf("helper called on invalid args")
		return atspiSetTextResult{}, nil
	}
	for _, args := range []string{
		`{"op":"set_text","element_id":1,"text":"hello"}`,
		`{"op":"set_text","snapshot_id":"g-set308","text":"hello"}`,
		`{"op":"set_text","snapshot_id":"g-set308","element_id":1,"text":""}`,
		`{"op":"set_text","snapshot_id":"g-set308","element_id":1,"text":"a\nb"}`,
		`{"op":"set_text","snapshot_id":"g-nope","element_id":1,"text":"hello"}`,
		`{"op":"set_text","snapshot_id":"g-set308","element_id":99,"text":"hello"}`,
	} {
		env.callErr(t, args)
	}
}

func TestInputSetTextInDefinition(t *testing.T) {
	def := newInputTool().Definition()
	props, _ := def.Parameters["properties"].(map[string]any)
	op, _ := props["op"].(map[string]any)
	enum, _ := op["enum"].([]string)
	found := false
	for _, e := range enum {
		if e == "set_text" {
			found = true
		}
	}
	if !found {
		t.Errorf("op enum = %v, want set_text present", enum)
	}
	if !strings.Contains(newInputTool().Description(), "set_text") {
		t.Errorf("description does not mention set_text")
	}
}
