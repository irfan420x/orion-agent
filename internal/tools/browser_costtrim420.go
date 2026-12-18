package tools

// r420 lane A costtrim420 (Atlas 97b1942c: DDG chain+title PASS
// 28,274 tok, over the 25k bar): the one-call chain result was
// verdict + full snapshot — page text at the default
// max_chars=8000 plus up to 100 interactive elements — resent in
// history on the final step. Act-and-report needs the verdict,
// title and first results, not the whole page: when max_chars
// was not explicitly raised, the chain snapshot caps text and
// elements (truncation named in the result; snapshot again or
// raise max_chars for more). Explicit max_chars is honoured
// exactly. Plain navigate/snapshot are byte-identical.

import "github.com/irfan/orion/internal/browserargs"

const (
	chainSnapshotTextChars420 = 2000
	chainSnapshotElements420  = 25
)

// chainSnapshotCaps420 resolves the chain snapshot text/element
// caps for one navigate-chain call.
func chainSnapshotCaps420(a browserargs.Args) (textChars, elements int) {
	if a.MaxCharsExplicit {
		return a.MaxChars, maxSnapshotElements
	}
	textChars = a.MaxChars
	if textChars > chainSnapshotTextChars420 {
		textChars = chainSnapshotTextChars420
	}
	return textChars, chainSnapshotElements420
}
