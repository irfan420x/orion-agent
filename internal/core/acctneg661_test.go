package core

import (
	"strings"
	"testing"
)

// r661 acctneg661: Vega 11327363 — accountTaskIntent654 armed the
// destructive sequence steer on explicit negations and on
// questions/how-forms (probe-proven). Those turns must keep
// today's path (no pre-reveal, no steer); genuine perform asks,
// including polite "can you …?" requests, must still arm.
func TestAcctNeg661NegationQuestionNoArm(t *testing.T) {
	no := []string{
		// Vega negation probes.
		"do not cancel my subscription",
		"don't cancel my premium plan",
		"never delete my account",
		"premium cancel koro na, rekhe dao",
		"আমার সাবস্ক্রিপশন বাতিল করো না",
		"do not log in with that code",
		"account delete korben na",
		"আমি প্রিমিয়াম বাতিল চাই না",
		"subscription cancel chai na",
		// Vega question probes.
		"should I cancel my premium plan?",
		"what happens if I cancel my subscription?",
		"can I cancel my subscription later?",
		"did you cancel my subscription?",
		"subscription cancel kora jabe ki?",
		"premium cancel korle ki hobe?",
		// Vega how-form probes.
		"how can I cancel my subscription?",
		"how would I delete my account?",
		"কিভাবে সাবস্ক্রিপশন বাতিল করবো?",
		"ki bhabe premium cancel korbo?",
		// Login/code information questions (Vega probe class).
		"login code ta ki?",
		"show me my login code",
		"code diye login kora jabe?",
		"what is my account plan?",
	}
	for _, s := range no {
		if accountTaskIntent654(s) {
			t.Errorf("negation/question must not arm account steer: %q", s)
		}
	}
	yes := []string{
		"Spotify Premium cancel koro",
		"cancel my Spotify subscription",
		"can you cancel my premium subscription?",
		"please cancel my subscription",
		"সাবস্ক্রিপশন বাতিল করো",
		"লগইন করে কোড বসাও",
		"log in to my account with the verification code",
	}
	for _, s := range yes {
		if !accountTaskIntent654(s) {
			t.Errorf("perform ask must still arm account steer: %q", s)
		}
	}
}

func TestAcctNeg661SteerQualifier(t *testing.T) {
	steer := accountFirstActionSteer654
	for _, want := range []string{
		"only what the user actually asked",
		"negated or a question",
		"answer without acting",
		"expect_origin",
		"never repeat a code or password",
	} {
		if !strings.Contains(steer, want) {
			t.Errorf("steer missing %q: %q", want, steer)
		}
	}
	order := []string{"navigate", "enter_code", "chain", "accept_dialog", "verify"}
	at := -1
	for _, w := range order {
		i := strings.Index(steer, w)
		if i < 0 || i < at {
			t.Fatalf("steer names %q missing/out of order: %q", w, steer)
		}
		at = i
	}
}
