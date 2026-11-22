package executor

import (
	"strings"
	"testing"
)

func TestGenerateKomaUUID(t *testing.T) {
	u1 := generateKomaUUID()
	u2 := generateKomaUUID()
	if u1 == "" || u2 == "" {
		t.Fatal("empty UUID generated")
	}
	if u1 == u2 {
		t.Fatalf("expected unique UUIDs, got %s and %s", u1, u2)
	}
	parts := strings.Split(u1, "-")
	if len(parts) != 5 {
		t.Fatalf("expected 5 segments in UUID, got %d in %s", len(parts), u1)
	}
}
