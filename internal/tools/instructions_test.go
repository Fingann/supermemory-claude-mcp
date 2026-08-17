package tools

import "testing"

// TestServerInstructions_WithinTruncationCap guards the orientation string: it
// must be present and stay within the 2KB cap, since Claude Code (and some
// other clients) truncate server instructions at 2048 bytes.
func TestServerInstructions_WithinTruncationCap(t *testing.T) {
	n := len(ServerInstructions)
	if n == 0 {
		t.Fatal("ServerInstructions must be non-empty")
	}
	if n > 2048 {
		t.Fatalf("ServerInstructions is %d bytes, exceeds the 2048-byte truncation cap", n)
	}
}
