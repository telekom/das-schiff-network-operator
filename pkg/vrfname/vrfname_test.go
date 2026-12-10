package vrfname

import "testing"

func TestSBRName(t *testing.T) {
	// Short single-VRF keys stay readable.
	if got := SBRName("blue"); got != "s-blue" {
		t.Errorf("SBRName(short) = %q, want s-blue", got)
	}
	// A key whose "s-" form would exceed MaxLen is hashed down to fit.
	long := SBRName("thirteen_chars_x") // "s-thirteen_chars_x" > 15
	if len(long) > MaxLen {
		t.Errorf("SBRName(long) = %q exceeds MaxLen", long)
	}
	if long[:2] != "s-" {
		t.Errorf("SBRName(long) = %q must keep the s- prefix", long)
	}
	// Multi-VRF combo keys (containing '+') are always hashed, never readable.
	combo := SBRName("blue+green")
	if len(combo) > MaxLen || combo == "s-blue+green" {
		t.Errorf("SBRName(combo) = %q should be a hashed name", combo)
	}
	if SBRName("blue+green") != combo {
		t.Error("SBRName not deterministic")
	}
}

func TestL2ANameUsesDistinctNamespace(t *testing.T) {
	key := "blue+green"
	l2a := L2AName(key)
	if len(l2a) > MaxLen {
		t.Fatalf("L2AName(%q) = %q exceeds MaxLen", key, l2a)
	}
	if l2a[:2] != "l-" {
		t.Errorf("L2AName(%q) = %q must keep the l- prefix", key, l2a)
	}
	if l2a == SBRName(key) {
		t.Errorf("L2AName and SBRName must differ for the same key, got %q", l2a)
	}
	if L2AName(key) != l2a {
		t.Error("L2AName is not deterministic")
	}
}
