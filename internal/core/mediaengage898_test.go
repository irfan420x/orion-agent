package core

import (
	"strings"
	"testing"
)

// r898 mediaengage898: media engage follow-ups ("channel
// ta subscribe koro", "video te comment lekho", "gan ta
// share koro") armed no pre-reveal intent at main
// e2e96d12 — mediacontrol581 had no subscribe/comment/
// share class and no channel noun, mediaplay580 needs a
// play verb, browserIntent379 needs browser/web ctx plus
// an open/click/type verb, computerUseIntent561 needs
// desktop ctx — so step 1 offered neither browser nor
// input/ground/launch for a one-action follow-up on the
// playing media. Bare verbs with no media noun/channel,
// file shares, statements, unsubscribe (acct654-owned)
// and negations keep today's path.
func TestMedia898EngageArms(t *testing.T) {
	yes := []string{
		"channel ta subscribe koro",
		"subscribe to the channel",
		"video tar channel ta subscribe koro",
		"youtube channel ta subscribe koro",
		"video te comment lekho",
		"video tay comment koro",
		"comment on the video",
		"gan ta share koro",
		"share the video",
		"video ta share dao",
		"চ্যানেলটা সাবস্ক্রাইব করো",
		"ভিডিওতে কমেন্ট করো",
		"ভিডিওটা শেয়ার করো",
		"গানটা শেয়ার করো",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
		if mediaPlayIntent580(s) {
			t.Errorf("engage follow-up must not arm play: %q", s)
		}
	}
	no := []string{
		"subscribe koro",
		"comment koro",
		"share koro",
		"file ta share koro",
		"share the file",
		"i subscribed to the channel",
		"channel ta subscribe koro na",
		"don't subscribe to the channel",
		"video te comment koro na",
		"gan ta share koro na",
		"ভিডিওটা শেয়ার করো না",
		"how to subscribe to a youtube channel",
		"channel ta unsubscribe koro",
		"share price ta bolo",
		"video tar comments gula dekhao",
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
	// Gap pin: neighbouring intents miss the engage form.
	if browserIntent379("channel ta subscribe koro") ||
		computerUseIntent561("channel ta subscribe koro") ||
		appInputIntent588("video te comment lekho") ||
		accountTaskIntent654("channel ta subscribe koro") {
		t.Error("neighbour intent unexpectedly owns engage form")
	}
	// Steer pin: the control steer names the engage class.
	for _, w := range []string{"subscribe", "comment", "share"} {
		if !strings.Contains(mediaControlFirstActionSteer581, w) {
			t.Errorf("control steer missing %q", w)
		}
	}
	// Earlier legs stay: play arms play, pause/like arm
	// control.
	if !mediaPlayIntent580("ekta bangla gan chalao") {
		t.Error("play leg regressed")
	}
	if !mediaControlIntent581("gan ta bondho koro") {
		t.Error("r581 control leg regressed")
	}
	if !mediaControlIntent581("gan ta like koro") {
		t.Error("r891 library leg regressed")
	}
}
