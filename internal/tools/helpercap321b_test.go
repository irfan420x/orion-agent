package tools

import (
	"context"
	"strings"
	"testing"
	"time"
)

// r321b: desktop helper/query children must be output-bounded and
// group-killed, like screenshot defaultExecCmd and inputkill320b.

func TestRunHelperProcessRefusesOversizedStdout321b(t *testing.T) {
	out, err := runHelperProcess(context.Background(), "sh",
		[]string{"-c", "head -c 5242880 /dev/zero | tr '\\0' x"}, 10*time.Second)
	if err == nil {
		t.Fatalf("oversized helper stdout accepted: %d bytes, want refusal", len(out))
	}
	if out != nil {
		t.Fatalf("refused helper returned %d bytes, want nil (never parse a prefix)", len(out))
	}
}

func TestRunHelperProcessSmallStdout321b(t *testing.T) {
	out, err := runHelperProcess(context.Background(), "sh",
		[]string{"-c", "printf hello"}, 5*time.Second)
	if err != nil || string(out) != "hello" {
		t.Fatalf("small helper output = %q, %v; want hello, nil", out, err)
	}
}

func TestLaunchRunQueryRefusesOversizedStdout321b(t *testing.T) {
	out, err := launchRunQuery(context.Background(), "sh", "-c",
		"head -c 2097152 /dev/zero | tr '\\0' x")
	if err == nil {
		t.Fatalf("oversized query stdout accepted: %d bytes, want refusal", len(out))
	}
	if out != "" {
		t.Fatalf("refused query returned %d bytes, want empty", len(out))
	}
}

func TestLaunchRunQueryKillsPipeHoldingGrandchild321b(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	// Direct child exits at once; the grandchild inherits the
	// stdout pipe and holds it for 5s. Bare CommandContext +
	// Output() blocks on pipe EOF long past the deadline.
	_, err := launchRunQuery(ctx, "sh", "-c", "sleep 5 >&1 & exit 0")
	elapsed := time.Since(start)
	if elapsed > 3*time.Second {
		t.Fatalf("query blocked %v past 300ms deadline (pipe-holding grandchild not group-killed), err=%v", elapsed, err)
	}
}

func TestLaunchRunQuerySmallStdout321b(t *testing.T) {
	out, err := launchRunQuery(context.Background(), "sh", "-c", "printf 'a\\nb\\n'")
	if err != nil || !strings.Contains(out, "a") {
		t.Fatalf("small query output = %q, %v; want lines, nil", out, err)
	}
}
