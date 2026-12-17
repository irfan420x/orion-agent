package tools

// r383 lane B: chain post-click load wait (claim note
// 2026-12-18-0614). Stub-conn seam: scripted evaluate replies in
// order (type, click, chainwait polls, snapshot); a poll error
// models the destroyed-context evaluate mid-navigation.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type chainWaitReply383b struct {
	reply string
	err   error
}

type stubChainWaitConn383b struct {
	loc     string
	replies []chainWaitReply383b
	polls   []chainWaitReply383b
	pollIdx int
	exprs   []string
}

func (c *stubChainWaitConn383b) engine() string  { return "firefox" }
func (c *stubChainWaitConn383b) pageURL() string { return c.loc }
func (c *stubChainWaitConn383b) currentURL(context.Context) (string, error) {
	return c.loc, nil
}
func (c *stubChainWaitConn383b) navigate(context.Context, string) error { return nil }
func (c *stubChainWaitConn383b) evaluate(_ context.Context, expr string) (string, error) {
	c.exprs = append(c.exprs, expr)
	if strings.Contains(expr, "chainwait383b") && len(c.polls) > 0 {
		r := c.polls[min(c.pollIdx, len(c.polls)-1)]
		c.pollIdx++
		return r.reply, r.err
	}
	if len(c.replies) == 0 {
		return "", nil
	}
	r := c.replies[0]
	c.replies = c.replies[1:]
	return r.reply, r.err
}
func (c *stubChainWaitConn383b) close() {}

func fastChainWait383b(t *testing.T) {
	t.Helper()
	oldPoll, oldNav, oldLoad := browserChainWait383bPoll, browserChainWait383bNavBudget, browserChainWait383bLoadBudget
	browserChainWait383bPoll = 5 * time.Millisecond
	browserChainWait383bNavBudget = 60 * time.Millisecond
	browserChainWait383bLoadBudget = 60 * time.Millisecond
	t.Cleanup(func() {
		browserChainWait383bPoll, browserChainWait383bNavBudget, browserChainWait383bLoadBudget = oldPoll, oldNav, oldLoad
	})
}

func chainWaitConn383b(polls []chainWaitReply383b) *stubChainWaitConn383b {
	replies := []chainWaitReply383b{
		{reply: `{"ok":true,"tag":"input","selector":"#q","verified":true,"held":12,"expected":12}`},
		{reply: `{"ok":true,"tag":"button","selector":"#go","text":"Search"}`},
	}
	replies = append(replies, chainWaitReply383b{reply: chainSnap379b})
	return &stubChainWaitConn383b{loc: "https://example.com/", replies: replies, polls: polls}
}

func TestBrowserChainWait383bWaitsForResultsLoad(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	conn := chainWaitConn383b([]chainWaitReply383b{
		{reply: `{"u":"https://example.com/","r":"complete"}`},
		{err: errors.New("context destroyed")},
		{reply: `{"u":"https://example.com/results","r":"loading"}`},
		{reply: `{"u":"https://example.com/results","r":"interactive"}`},
	})
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if len(conn.exprs) != 7 {
		t.Fatalf("evaluates = %d, want type+click+4 polls+snapshot", len(conn.exprs))
	}
	for i := 2; i < 6; i++ {
		if !strings.Contains(conn.exprs[i], "chainwait383b") {
			t.Errorf("evaluate %d is not a chainwait poll: %.80q", i, conn.exprs[i])
		}
	}
	for _, want := range []string{"typed", "clicked", "Title: Results"} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "still loading") {
		t.Errorf("out claims still loading after interactive:\n%s", out)
	}
}

func TestBrowserChainWait383bNoNavClickProceeds(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	polls := []chainWaitReply383b{{reply: `{"u":"https://example.com/","r":"complete"}`}}
	conn := chainWaitConn383b(polls)
	start := time.Now()
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("no-nav chain took %v, want bounded by nav budget", elapsed)
	}
	if !strings.Contains(out, "clicked") || !strings.Contains(out, "Title: Results") {
		t.Errorf("out missing clicked/snapshot:\n%s", out)
	}
	if strings.Contains(out, "still loading") {
		t.Errorf("no-nav click must not claim still loading:\n%s", out)
	}
}

func TestBrowserChainWait383bStillLoadingHonest(t *testing.T) {
	swapResolver(t, publicResolver())
	fastChainWait383b(t)
	polls := []chainWaitReply383b{{reply: `{"u":"https://example.com/results","r":"loading"}`}}
	conn := chainWaitConn383b(polls)
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if !strings.Contains(out, "still loading") {
		t.Errorf("out must honestly note still loading:\n%s", out)
	}
	if !strings.Contains(out, "Title: Results") {
		t.Errorf("snapshot must still be returned:\n%s", out)
	}
}
