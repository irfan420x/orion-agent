package tools

import "testing"

// r346b: a child popup/OOPIF loadEventFired (child session, Page
// enabled on children since r325) must not signal the main load;
// the main-session event signals first-wins, never blocking.
func TestBrowserLoadSession346bChildIgnored(t *testing.T) {
	loadCh := make(chan struct{}, 1)
	if signalMainLoad346b(loadCh, "child-session-1") {
		t.Fatal("child-session load reported as main load")
	}
	select {
	case <-loadCh:
		t.Fatal("child-session load signalled loadCh")
	default:
	}
}

func TestBrowserLoadSession346bMainSignalsFirstWins(t *testing.T) {
	loadCh := make(chan struct{}, 1)
	if !signalMainLoad346b(loadCh, "") {
		t.Fatal("main-session load not signalled")
	}
	// Second main load (redirect chain) must not block or panic.
	if signalMainLoad346b(loadCh, "") {
		t.Fatal("second main load reported as first")
	}
	select {
	case <-loadCh:
	default:
		t.Fatal("loadCh empty after main load")
	}
	// Child event after main load stays ignored.
	if signalMainLoad346b(loadCh, "child-session-2") {
		t.Fatal("child-session load after main reported as main")
	}
	select {
	case <-loadCh:
		t.Fatal("child-session load signalled loadCh after main")
	default:
	}
}
