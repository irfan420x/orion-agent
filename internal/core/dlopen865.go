package core

// r865 Lane A dlopen865: Downloads proof leg (claim b9693885).
// "Downloads folder kholo" / "open Downloads" /
// "ডাউনলোডস ফোল্ডার খোলো" fell through every pre-reveal intent
// at main 9d748ad5: applaunch582 excludes any "download"
// substring and has no downloads noun, winstate587 excludes
// download+kholo, computeruse561 needs app/window/screen ctx.
// launch/ground/input stayed deferred, so the audit Downloads
// task (69,144 tokens, unverified) started with tool_search /
// skill / shell xdg-open detours and could claim the folder
// open with no file-manager window/path evidence.
//
// Fix, same pattern as r582/r587: pure intent core
// (strings/regexp only — Windows-ready, no OS layer; the
// Downloads path itself is resolved by the launch tool's
// file kind on the host) plus thin wiring in agent.go. The
// steer requires launch-then-ground proof: the final may
// claim Downloads open only when ground showed a file-manager
// window on Downloads; otherwise it says what ground showed.
// Download-a-file, media, how-to and close asks keep today's
// path. Non-downloads turns are byte-identical.
//
// r881 dlshow881: Banglish/Bengali show forms (dekhao /
// dekhiye dao / দেখাও / দেখিয়ে দাও) join the verb set —
// no show form armed: "show" also contains the "how"
// how-to exclusion substring, so that exclusion is now
// word-boundary (\bhow\b). Negated asks stay unarmed.
//
// r889 dlgo889: go-to forms (jao / niye jao / go to /
// take me to / যাও / নিয়ে যাও) join the verb set —
// "downloads folder e jao" armed nothing and no sibling
// owns it (applaunch582/winstate587 exclude "download",
// computeruse561 needs desktop ctx). Negated go-to and
// download-page (browser) asks stay unarmed.
//
// r896 folder896: standard-folder open beyond Downloads.
// "documents folder kholo" / "pictures folder dekhao" /
// "home folder kholo" / "ডকুমেন্টস ফোল্ডার খোলো" armed
// nothing at main e79afaaf — the noun set was
// downloads-only, applaunch582 has no documents/
// pictures/home-folder noun, computeruse561 needs
// app/window/screen ctx. Same failure class as r865:
// launch/ground/input deferred, tool_search/shell
// detours, open claim with no window/path evidence.
// The launch tool already resolves a bare standard-
// folder name under home, so documents/pictures nouns
// and the home-folder qualifier (bare "home"/"home
// page" stays unowned/browser) join the noun set and
// the steer picker names the asked folder, Downloads
// steer byte-identical. Music/Videos folders stay out:
// the media guard owns those nouns.

import (
	"regexp"
	"strings"
)

var (
	dlOpenNoun865 = regexp.MustCompile(`\b(?:downloads?|documents|pictures|(?:document|picture|home)\s+folder)\b`)
	folderDoc896  = regexp.MustCompile(`\b(?:documents|document\s+folder)\b`)
	folderPic896  = regexp.MustCompile(`\b(?:pictures|picture\s+folder)\b`)
	folderHome896 = regexp.MustCompile(`\bhome\s+folder\b`)
	dlOpenHow865  = regexp.MustCompile(`\bhow\b`)
	dlOpenVerb865 = regexp.MustCompile(`\b(?:kholo|khulo|khule|dekhao|dekhiye|dekha|open|launch|show|jao)\b`)
)

// dlOpenIntent865 reports whether input asks to open the
// Downloads folder itself, as opposed to downloading a file,
// playing media from it, asking how, or closing it. Narrow on
// purpose: a false positive costs three tool definitions plus
// the steer; a false negative keeps today's tool_search path.
func dlOpenIntent865(input string) bool {
	s := strings.ToLower(input)
	if dlOpenHow865.MatchString(s) || containsAny379(s, "kivabe", "ki bhabe", "কীভাবে",
		"bondho", "close", "gan", "song", "music", "video",
		"youtube", "গান", "ভিডিও", "বন্ধ কর",
		"download koro", "download kore", "download this",
		"dekhao na", "kholo na", "don't open", "do not open",
		"don't show", "do not show", "দেখাও না", "খোলো না",
		"jao na", "যাও না", "don't go", "do not go",
		"download page", "downloads page",
		"documents page", "document page", "pictures page",
		"picture page", "home page", "google docs",
		"google drive",
		"download it", "http://", "https://") {
		return false
	}
	verb := dlOpenVerb865.MatchString(s) ||
		containsAny379(s, "খোলো", "খুলো", "খুলে", "দেখাও", "দেখিয়ে",
			"go to ", "take me to ", "যাও")
	if !verb {
		return false
	}
	return dlOpenNoun865.MatchString(s) ||
		containsAny379(s, "ডাউনলোডস", "ডাউনলোড ফোল্ডার",
			"ডকুমেন্ট", "পিকচার্স", "হোম ফোল্ডার")
}

// dlOpenFirstActionSteer865 rides after the history on a
// Downloads-open turn only. Proof rule: launch is not proof;
// ground showing the file-manager window on Downloads is.
const dlOpenFirstActionSteer865 = "Downloads folder task: the launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not open the folder with shell_exec (no xdg-open). Make your first tool call launch with kind=file and the Downloads folder as target, then ground to verify a file-manager window actually shows Downloads. Claim Downloads is open only if ground showed that window/path; if ground shows a different folder or no window, say exactly that instead of guessing, and do not launch a second copy. Report only what ground showed."

// dlOpenSteer896 picks the first-action steer for a
// folder-open turn (mediaPlaySteer878 precedent):
// Downloads asks keep the r865 steer byte-identical,
// other standard folders get the same launch+ground
// proof steer naming the asked folder, never Downloads.
func dlOpenSteer896(input string) string {
	s := strings.ToLower(input)
	folder := ""
	switch {
	case folderDoc896.MatchString(s) || strings.Contains(s, "ডকুমেন্ট"):
		folder = "Documents"
	case folderPic896.MatchString(s) || strings.Contains(s, "পিকচার্স"):
		folder = "Pictures"
	case folderHome896.MatchString(s) || strings.Contains(s, "হোম ফোল্ডার"):
		folder = "Home"
	default:
		return dlOpenFirstActionSteer865
	}
	return "Folder task: the launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not open the folder with shell_exec (no xdg-open). Make your first tool call launch with kind=file and the " + folder + " folder as target, then ground to verify a file-manager window actually shows " + folder + ". Claim " + folder + " is open only if ground showed that window/path; if ground shows a different folder or no window, say exactly that instead of guessing, and do not launch a second copy. Report only what ground showed."
}

// preRevealDlOpen865 reveals launch+ground+input for this
// session when the turn is a Downloads-open task and the
// tools are registered and skill-allowed, so step 1 already
// offers them. Returns true when at least one tool was
// revealed (the steer may ride, subject to the steers above
// it in agent.go).
func (a *Agent) preRevealDlOpen865(input string) bool {
	if !dlOpenIntent865(input) {
		return false
	}
	var names []string
	for _, name := range []string{"launch", "ground", "input"} {
		if _, ok := a.tools.Get(name); !ok {
			continue
		}
		if allowed, _ := a.skillAllows(name); !allowed {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return false
	}
	a.revealTools(names)
	return true
}
