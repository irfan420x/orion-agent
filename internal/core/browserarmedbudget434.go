package core

// F19 (formerly r434/r439 armed budget): extracted owner legs no
// longer exist, so the 25,000 simple-browser regime binds on the
// armed type/click turn itself for the whole turn — a valid-but-
// failed complex call, or a completed leg, must not switch it off
// and burn to the grace ceiling. Secret/login turns are exempt
// (cf.secretTurn439, the r423 typed-secret predicate): interactive
// login grace governs there. This binds budget only; it never
// adds, completes or rewrites a proposed call.

// armedUndone434 reports whether explicit type/click legs are
// still outstanding on an armed turn (evidence withholding).
func (s *toolTurnState) armedUndone434() bool {
	return s.cf.armed && !s.cf.chainDone
}

// armedBudgetBinds439 reports whether the armed 25k budget binds
// this step: armed type/click turn, whole turn, secret exempt.
func (s *toolTurnState) armedBudgetBinds439() bool {
	return s.cf.armed && !s.cf.secretTurn439
}
