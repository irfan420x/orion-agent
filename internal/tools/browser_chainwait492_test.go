package tools

// r492 lane A: lean385 item 4 — same-URL reload (submit-to-
// same-URL) polls {u:<same>, r:"loading"}; expiry must honestly
// say still loading, and a completed same-URL reload must not
// falsely hint URL-unchanged (wasted snapshot-again step).

import (
	"context"
	"strings"
	"testing"
)

func TestBrowserChainWait492SameURLLoadingHonest(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	polls := []chainWaitReply383b{{reply: `{"u":"https://example.com/","r":"loading"}`}}
	conn := chainWaitConn383b(polls)
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if !strings.Contains(out, "still loading") {
		t.Errorf("same-URL loading expiry must note still loading:\n%s", out)
	}
	if strings.Contains(out, "URL unchanged") {
		t.Errorf("loading page must not be labelled URL unchanged:\n%s", out)
	}
	if !strings.Contains(out, "Title: Results") {
		t.Errorf("snapshot must still be returned:\n%s", out)
	}
}

func TestBrowserChainWait492SameURLReloadCompletes(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	polls := []chainWaitReply383b{
		{reply: `{"u":"https://example.com/","r":"loading"}`},
		{reply: `{"u":"https://example.com/","r":"complete"}`},
	}
	conn := chainWaitConn383b(polls)
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if strings.Contains(out, "still loading") {
		t.Errorf("completed reload must not claim still loading:\n%s", out)
	}
	if strings.Contains(out, "URL unchanged") {
		t.Errorf("completed same-URL reload must not hint URL unchanged:\n%s", out)
	}
	if !strings.Contains(out, "clicked") || !strings.Contains(out, "Title: Results") {
		t.Errorf("out missing clicked/snapshot:\n%s", out)
	}
}
