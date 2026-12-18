package tools

// r507 lane A: Vega chainwait492 residual — loading (or
// navigated/erroring) then an undecodable poll returned
// settled (false,false), losing still-loading honesty.
// Undecodable with no such prior state stays innocent.

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestBrowserChainWait507LoadingThenUndecodableHonest(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	polls := []chainWaitReply383b{
		{reply: `{"u":"https://example.com/","r":"loading"}`},
		{reply: `not-json`},
	}
	conn := chainWaitConn383b(polls)
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if !strings.Contains(out, "still loading") {
		t.Errorf("loading then undecodable must note still loading:\n%s", out)
	}
	if strings.Contains(out, "URL unchanged") {
		t.Errorf("loading page must not be labelled URL unchanged:\n%s", out)
	}
	if !strings.Contains(out, "Title: Results") {
		t.Errorf("snapshot must still be returned:\n%s", out)
	}
}

func TestBrowserChainWait507ErrorThenUndecodableHonest(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	polls := []chainWaitReply383b{
		{err: errors.New("context destroyed")},
		{reply: `{"u":"","r":"complete"}`},
	}
	conn := chainWaitConn383b(polls)
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if !strings.Contains(out, "still loading") {
		t.Errorf("error then undecodable must note still loading:\n%s", out)
	}
}

func TestBrowserChainWait507UndecodableFirstInnocent(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	polls := []chainWaitReply383b{{reply: `not-json`}}
	conn := chainWaitConn383b(polls)
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if strings.Contains(out, "still loading") {
		t.Errorf("undecodable first poll must not claim still loading:\n%s", out)
	}
	if !strings.Contains(out, "clicked") || !strings.Contains(out, "Title: Results") {
		t.Errorf("out missing clicked/snapshot:\n%s", out)
	}
}
