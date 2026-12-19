package memory

import (
	"math"
	"testing"
)

// memconf630: strconv.ParseFloat accepts "NaN" with no error and
// both range comparisons (c < 0, c > 1) are false for NaN, so a
// frontmatter `confidence: NaN` loaded as a valid memory outside
// the documented [0,1] contract, Validate() waved a NaN
// confidence through, and MarshalTypedMemory silently dropped it
// (NaN > 0 is false). NaN must be refused at both public seams.
func TestMemConf630NaNConfidenceRejected(t *testing.T) {
	for _, v := range []string{"NaN", "nan", "+Inf", "-Inf", "Inf", "banana", "-0.1", "1.1"} {
		text := "---\nname: X\ndescription: Y\ntype: user\nconfidence: " + v + "\n---\nBody.\n"
		if _, err := ParseTypedMemory([]byte(text)); err == nil {
			t.Errorf("ParseTypedMemory confidence %q: expected error, got none", v)
		}
	}
	base := TypedMemory{Name: "X", Description: "Y", Type: TypeUser, Body: "Body."}
	for _, c := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -0.1, 1.1} {
		m := base
		m.Confidence = c
		if err := m.Validate(); err == nil {
			t.Errorf("Validate confidence %v: expected error, got none", c)
		}
		if _, err := MarshalTypedMemory(m); err == nil {
			t.Errorf("MarshalTypedMemory confidence %v: expected error, got none", c)
		}
	}
	// Innocents pinned: boundary and ordinary values still work
	// through parse, validate and marshal round-trip.
	for _, v := range []string{"0", "0.00", "0.5", "1", "1.00"} {
		text := "---\nname: X\ndescription: Y\ntype: user\nconfidence: " + v + "\n---\nBody.\n"
		if _, err := ParseTypedMemory([]byte(text)); err != nil {
			t.Errorf("ParseTypedMemory confidence %q: unexpected error %v", v, err)
		}
	}
	for _, c := range []float64{0, 0.5, 1} {
		m := base
		m.Confidence = c
		if err := m.Validate(); err != nil {
			t.Errorf("Validate confidence %v: unexpected error %v", c, err)
		}
		data, err := MarshalTypedMemory(m)
		if err != nil {
			t.Fatalf("MarshalTypedMemory confidence %v: %v", c, err)
		}
		parsed, err := ParseTypedMemory(data)
		if err != nil {
			t.Fatalf("ParseTypedMemory round-trip confidence %v: %v", c, err)
		}
		if parsed.Confidence != c {
			t.Errorf("round-trip confidence: got %v want %v", parsed.Confidence, c)
		}
	}
}
