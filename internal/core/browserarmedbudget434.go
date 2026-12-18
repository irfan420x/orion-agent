package core

// r434 lane A armedbudget: Atlas 29b2da76 live FAIL 55,984
// tok, ceiling 65,536, type/click/title NOT done
// (clickrepair432 main 426e076f deployed).
//
// Root cause: r432 made the complex latch validity-aware, but
// a Parse-valid click/type/chain call whose execution FAILS
// still latches complexFlow and permanently switches off the
// r314 25,000 enforcement while the armed legs stay undone
// (cf.chainDone false). The turn is then bounded only by the
// 65,536 base / 131,072 grace ceiling — classification widened
// the budget with zero progress (Vega research 358bd51a P0-1).
// Red proof: one failed valid click + plain navigates burned
// 128,000/131,072 in the scripted seam.
//
// Fix: while an armed turn's extracted legs are still undone,
// the 25,000 enforcement (pre-step stop, reserve-final with
// the one r416 chain continuation, checkpoints, backstop)
// binds regardless of the complex latch. Extracted legs are
// required: secret/login turns extract empty (chainSecret
// refusal), so r289 login grace is untouched. Chain success
// or gate denial sets cf.chainDone and releases the budget
// for the final answer. Agent.go also moves the synth409/
// repair432 rewrite before pending classification, so a
// deterministic leg is never refused by the backstop as a
// raw simple/invalid shape.

// armedUndone434 reports whether the armed 25k budget binds:
// type/click intent with extracted owner legs not yet done.
func (s *toolTurnState) armedUndone434() bool {
	return s.cf.armed && !s.cf.chainDone &&
		(s.cs.value != "" || s.cs.label != "")
}

// armedBudgetBinds439 reports whether the armed 25k budget
// binds this step: type/click intent with extracted owner
// legs, for the WHOLE turn. r439 passcap: Atlas 2bdd2e3e
// originrepair436 live PASS title/type/click at 72,671 tok —
// chainDone released armedUndone434 at the first successful
// leg and post-chain steps (intercept about:blank recovery)
// burned under the 131,072 grace ceiling, no force-final.
// Binding whole-turn keeps reserve-final guaranteeing the
// tool-free final fits; chain success at low used still
// allows evidence steps until the projection binds. Secret/
// login turns extract no legs, so r289 grace is untouched.
func (s *toolTurnState) armedBudgetBinds439() bool {
	return s.cf.armed && (s.cs.value != "" || s.cs.label != "")
}
