package core

import "testing"

// r891 medialib891: media library follow-ups ("gan ta like
// koro", "gan ta playlist e save koro", "queue the song")
// armed no pre-reveal intent at main 7808bc0e —
// mediacontrol581 had no like/save/queue class, mediaplay580
// needs a play verb, browserIntent379 needs an open/click/
// type verb, computerUseIntent561 needs desktop ctx — so
// step 1 offered neither browser nor input/ground/launch
// for a one-action follow-up on the playing media.
// Statements ("i like this song"), bare verbs with no media
// noun/target, file saves and negations keep today's path.
func TestMedia891LibraryArms(t *testing.T) {
	yes := []string{
		"gan ta like koro",
		"youtube video ta like dao",
		"like the video",
		"like this song",
		"gan ta playlist e save koro",
		"add the song to my playlist",
		"save this video to watch later",
		"gan ta queue te add koro",
		"queue the song",
		"গানটা লাইক করো",
		"গানটা প্লেলিস্টে সেভ করো",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
		if mediaPlayIntent580(s) {
			t.Errorf("library follow-up must not arm play: %q", s)
		}
	}
	no := []string{
		"i like this song",
		"i really like the video",
		"like koro",
		"file ta save koro",
		"save the file to downloads",
		"don't like the video",
		"gan ta like koro na",
		"গানটা লাইক করো না",
		"how to like a video on youtube",
		"gan ta playlist e save koro na",
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
	// Earlier legs stay: play arms play, pause/speed arm
	// control.
	if !mediaPlayIntent580("ekta bangla gan chalao") {
		t.Error("play leg regressed")
	}
	if !mediaControlIntent581("gan ta bondho koro") {
		t.Error("r581 control leg regressed")
	}
	if !mediaControlIntent581("gan ta slow koro") {
		t.Error("r887 speed leg regressed")
	}
	if !mediaControlIntent581("video te subtitle on koro") {
		t.Error("r884 subtitle leg regressed")
	}
}
