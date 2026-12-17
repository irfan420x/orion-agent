package tools

// r390 lane A: post-click URL settle (Atlas 1899f10b: chain PASS
// but "URL not settled homepage"). chainwait383b flaws pinned
// here: an evaluate error marked navigated=true, so the next poll
// answering on the OLD page (URL unchanged, readyState complete)
// returned "settled" and the snapshot silently read the homepage;
// a changed intermediate redirect URL settled on first sighting;
// no-navigation expiry was silent and always burned the full nav
// budget. Stub-conn seam as chainwait383b tests.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBrowserURLSettle390ErrorThenHomepageNotSettled(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	conn := chainWaitConn383b([]chainWaitReply383b{
		{err: errors.New("context destroyed")},
		{reply: `{"u":"https://example.com/","r":"complete"}`},
	})
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if conn.pollIdx < 4 {
		t.Errorf("polls = %d, want keep waiting past error+old-page-complete", conn.pollIdx)
	}
	if !strings.Contains(out, "URL unchanged post-click") {
		t.Errorf("out must honestly note URL unchanged:\n%s", out)
	}
	if !strings.Contains(out, "clicked") || !strings.Contains(out, "Title: Results") {
		t.Errorf("out missing clicked/snapshot:\n%s", out)
	}
}

func TestBrowserURLSettle390IntermediateURLNotSettled(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	conn := chainWaitConn383b([]chainWaitReply383b{
		{reply: `{"u":"https://example.com/redir","r":"interactive"}`},
		{reply: `{"u":"https://example.com/results","r":"interactive"}`},
		{reply: `{"u":"https://example.com/results","r":"complete"}`},
	})
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if conn.pollIdx != 3 {
		t.Errorf("polls = %d, want 3 (settle only on stable final URL)", conn.pollIdx)
	}
	if strings.Contains(out, "URL unchanged") || strings.Contains(out, "still loading") {
		t.Errorf("settled navigation must carry no settle warning:\n%s", out)
	}
}

func TestBrowserURLSettle390NoNavStableEarlyExit(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	browserChainWait383bNavBudget = 2 * time.Second
	conn := chainWaitConn383b([]chainWaitReply383b{
		{reply: `{"u":"https://example.com/","r":"complete"}`},
	})
	start := time.Now()
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("no-nav chain took %v, want stable-URL early exit well under nav budget", elapsed)
	}
	if !strings.Contains(out, "URL unchanged post-click") {
		t.Errorf("out must honestly note URL unchanged:\n%s", out)
	}
	if strings.Contains(out, "still loading") {
		t.Errorf("no-nav click must not claim still loading:\n%s", out)
	}
}
