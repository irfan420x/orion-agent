package tools

// r348 lane A: DevTools-connection-death fast-fail for the CDP
// extract path's load/settle waits, closing the disjoint leg of
// the crash329b silent-hang class.
//
// Before: drivePage's load wait selected only loadCh /
// crash329b.ch / navCtx.Done (browserNavTimeout=20s) and its
// settle wait only time.After / crash329b.ch / ctx.Done.
// cdpClient.done closes exactly when readLoop exits (WS death:
// browser process killed/OOM, tab closed by the page, socket
// drop), and r321 made calls fail fast on it — but a
// whole-browser/tab death fires no Inspector.targetCrashed on
// the dead socket, so the waits burned the full timeout and
// extraction then failed generic, with no phase evidence.
//
// Now: both waits also select client.done and fail fast with
// the dialog/auth/continue-failed evidence drains. Wording
// does not claim the page caused it (unlike crash329b, a
// connection death may be transient), so a retry is not
// discouraged. Innocent path is byte-identical: same channels,
// same timeout, same loadTimedOut semantics. The BiDi session
// path needs no leg: navigate/evaluate are calls (r321).
// Residuals: death during evaluate already fails fast via
// deadErr; live Chromium kill-during-load proof UNVERIFIED.

import "time"

// browserWait348 is the outcome of a drivePage load/settle wait.
type browserWait348 int

const (
	waitFired348    browserWait348 = iota // load fired / settle elapsed
	waitCrash348                          // main-renderer crash, evidence in string
	waitConnDead348                       // DevTools connection died
	waitTimeout348                        // load wait timed out (slow page)
	waitCtx348                            // caller context done (settle only)
)

// waitBrowserLoad348 waits for load, crash, connection death, or
// the nav timeout, whichever first.
func waitBrowserLoad348(loadCh <-chan struct{}, crashCh <-chan string, done <-chan struct{}, timeout <-chan struct{}) (browserWait348, string) {
	select {
	case <-loadCh:
		return waitFired348, ""
	case ev := <-crashCh:
		return waitCrash348, ev
	case <-done:
		return waitConnDead348, ""
	case <-timeout:
		return waitTimeout348, ""
	}
}

// waitBrowserSettle348 waits out the settle delay unless the
// renderer crashes, the connection dies, or the caller cancels.
func waitBrowserSettle348(settle time.Duration, crashCh <-chan string, done <-chan struct{}, ctxDone <-chan struct{}) (browserWait348, string) {
	select {
	case <-time.After(settle):
		return waitFired348, ""
	case ev := <-crashCh:
		return waitCrash348, ev
	case <-done:
		return waitConnDead348, ""
	case <-ctxDone:
		return waitCtx348, ""
	}
}
