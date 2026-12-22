package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// Aux vision: main model or-free cannot see; capture first, route
// the image to the configured vision model, return text only.
func fakeAux(calls *int) AuxVisionDeps {
	return AuxVisionDeps{
		Provider: "deepseek", Model: "deepseek-flash",
		Describe: func(ctx context.Context, img []byte, mime, prompt string) (string, model.Usage, error) {
			*calls++
			if len(img) == 0 || mime == "" || prompt == "" {
				return "", model.Usage{}, errors.New("empty aux input")
			}
			return "A Kate window with notes.txt open.", model.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120}, nil
		},
	}
}

func TestScreenshotAuxVisionDescribesForTextModel(t *testing.T) {
	env := newFakeScreenshotEnv(t)
	calls := 0
	env.tool.aux = fakeAux(&calls)
	ctx := WithVisionInfo(context.Background(), "or-free", "or-free")
	res, err := env.tool.ExecuteResult(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("screenshot aux = %v, want nil", err)
	}
	if env.captures != 1 || calls != 1 {
		t.Errorf("captures=%d auxCalls=%d, want 1/1 (capture first, then aux)", env.captures, calls)
	}
	if len(res.Images) != 0 {
		t.Errorf("aux result carries %d image(s), want 0 (no image bytes to text model/history)", len(res.Images))
	}
	s := parseSummary(t, res)
	if !strings.Contains(s.Description, "Kate window") || s.VisionRoute != "aux" || s.AuxModel != "deepseek-flash" {
		t.Errorf("summary = %+v, want aux description + route", s)
	}
	if res.Usage == nil || res.Usage.TotalTokens != 120 {
		t.Errorf("usage = %+v, want 120 counted", res.Usage)
	}
}

func TestScreenshotNoVisionRouteDeniesBeforeCapture(t *testing.T) {
	// D11 pre-denial (shotlock850): blind main + no aux + not
	// send_to_user denies BEFORE capture — zero captures, no
	// image, no file. (Was DeniesAfterCapture/captures=1,
	// stale against the D11 pre-check.)
	env := newFakeScreenshotEnv(t)
	ctx := WithVisionInfo(context.Background(), "or-free", "or-free")
	res, err := env.tool.ExecuteResult(ctx, json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "aux_vision") {
		t.Fatalf("err = %v, want denial naming aux_vision config", err)
	}
	if env.captures != 0 {
		t.Errorf("captures=%d, want 0 (pre-denial, nothing captured)", env.captures)
	}
	if len(res.Images) != 0 {
		t.Errorf("denial returned %d image(s), want 0", len(res.Images))
	}
	assertNoCaptureFiles(t, env)
}

func TestScreenshotSensitiveRefusalBeforeAux(t *testing.T) {
	env := newFakeScreenshotEnv(t)
	calls := 0
	env.tool.aux = fakeAux(&calls)
	env.tool.windowTitles = func(ctx context.Context) ([]string, error) {
		return []string{"Bitwarden Vault"}, nil
	}
	ctx := WithVisionInfo(context.Background(), "or-free", "or-free")
	_, err := env.tool.ExecuteResult(ctx, json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "password manager") {
		t.Fatalf("err = %v, want sensitive refusal", err)
	}
	if env.captures != 0 || calls != 0 {
		t.Errorf("captures=%d aux=%d, want 0/0 (sensitive refusal preserved, nothing sent)", env.captures, calls)
	}
	if strings.Contains(err.Error(), "Bitwarden") {
		t.Errorf("refusal echoes sensitive title: %v", err)
	}
}

func TestScreenshotAuxFailureCountsUsageNoImage(t *testing.T) {
	env := newFakeScreenshotEnv(t)
	env.tool.aux = AuxVisionDeps{Provider: "deepseek", Model: "deepseek-flash",
		Describe: func(ctx context.Context, img []byte, mime, prompt string) (string, model.Usage, error) {
			return "", model.Usage{TotalTokens: 50}, errors.New("402 insufficient balance")
		}}
	ctx := WithVisionInfo(context.Background(), "or-free", "or-free")
	res, err := env.tool.ExecuteResult(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("err = %v, want result carrying usage", err)
	}
	if len(res.Images) != 0 || !strings.Contains(res.Text, "402") {
		t.Errorf("res = %+v, want error text, no image", res)
	}
	if res.Usage == nil || res.Usage.TotalTokens != 50 {
		t.Errorf("usage = %+v, want 50 counted even on aux failure", res.Usage)
	}
}

func TestGroundAuxVisionTextOnly(t *testing.T) {
	resetGroundSnapshots()
	env := newFakeGroundEnv(t)
	calls := 0
	env.tool.aux = fakeAux(&calls)
	ctx := WithVisionInfo(context.Background(), "or-free", "or-free")
	ctx = WithVisionSupport(ctx, false)
	res, err := env.tool.ExecuteResult(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("ground aux = %v, want nil", err)
	}
	if len(res.Images) != 0 {
		t.Errorf("ground aux carries %d image(s), want 0", len(res.Images))
	}
	if calls != 1 {
		t.Errorf("aux calls=%d, want 1", calls)
	}
	var s groundSummary
	if err := json.Unmarshal([]byte(res.Text), &s); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.Description, "Kate") || s.VisionRoute != "aux" || len(s.Elements) == 0 {
		t.Errorf("summary desc=%q route=%q elements=%d", s.Description, s.VisionRoute, len(s.Elements))
	}
	if res.Usage == nil || res.Usage.TotalTokens != 120 {
		t.Errorf("usage=%+v want 120", res.Usage)
	}
}

func TestGroundNoRouteTextElementsOnly(t *testing.T) {
	resetGroundSnapshots()
	env := newFakeGroundEnv(t)
	ctx := WithVisionSupport(WithVisionInfo(context.Background(), "or-free", "or-free"), false)
	res, err := env.tool.ExecuteResult(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("ground no-route = %v, want text elements", err)
	}
	if len(res.Images) != 0 {
		t.Errorf("images=%d want 0", len(res.Images))
	}
	var s groundSummary
	if err := json.Unmarshal([]byte(res.Text), &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Elements) == 0 || s.VisionRoute != "none" {
		t.Errorf("elements=%d route=%q", len(s.Elements), s.VisionRoute)
	}
}
