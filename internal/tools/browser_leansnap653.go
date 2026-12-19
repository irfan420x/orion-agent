package tools

// r653 lane A leansnap653 (browser gap #5, benchmark 4df03ca7
// Spotify cancel): click/type/scroll already return no snapshot
// and chain/multileg snapshots are capped (costtrim420), but
// plain navigate, snapshot, verify and enter_code each returned
// the full default snapshot — 8000 chars of text plus up to 100
// element lines — resent in history on every later step of a
// multi-step flow. The default snapshot is now lean (2000 chars
// / 50 elements, truncation named with the raise-max_chars
// escape); an explicit max_chars is honoured exactly, full
// elements included, byte-identical to before. Verify keeps
// (and gains) ability: its verdict is computed over the full
// page evidence, only the returned evidence is lean.
//
// Pure platform-independent core (Windows-ready): caps and
// evidence shaping take plain values; the only wiring is which
// snapshot calls pass through leanSessionSnapshot653.

import (
	"context"

	"github.com/irfan/orion/internal/browserargs"
)

const (
	leanSnapTextChars653 = 2000
	leanSnapElements653  = 50
)

// leanSnapshotCaps653 resolves the snapshot text/element caps
// for one snapshot-bearing session call (navigate/snapshot/
// verify/enter_code). Explicit max_chars wins exactly.
func leanSnapshotCaps653(a browserargs.Args) (textChars, elements int) {
	if a.MaxCharsExplicit {
		return a.MaxChars, maxSnapshotElements
	}
	textChars = a.MaxChars
	if textChars > leanSnapTextChars653 {
		textChars = leanSnapTextChars653
	}
	return textChars, leanSnapElements653
}

// fullEvidence653 is the complete verify evidence from a parsed
// snapshot: canonical Origin header (r658: verifyState650 binds
// it exactly to expect_origin; no derivable origin => no header
// => verdict fails closed) plus all visible text. Element
// labels/selectors/hrefs are affordances, not state evidence
// (Vega 0961ee71), and title is excluded by construction.
func fullEvidence653(snap sessionSnapshot) string {
	origin, err := browserargs.OriginOf(snap.URL)
	if err != nil {
		return snap.Text
	}
	return "Origin: " + origin + "\n\n" + snap.Text
}

// leanSessionSnapshot653 is the snapshot call for navigate/
// snapshot/verify/enter_code: lean-capped formatted snapshot
// plus the full evidence (verify verdict input; other callers
// ignore it).
func (t *browserTool) leanSessionSnapshot653(ctx context.Context, conn browserSessionConn, a browserargs.Args) (string, string, error) {
	textChars, elementCap := leanSnapshotCaps653(a)
	formatted, snap, err := t.sessionSnapshotCore653(ctx, conn, textChars, "", elementCap)
	if err != nil {
		return "", "", err
	}
	return formatted, fullEvidence653(snap), nil
}
