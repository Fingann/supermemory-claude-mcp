package tools

import (
	"strings"
	"supermemory-mcp/internal/scope"
	"testing"
)

// TestServerInstructions_WithinTruncationCap guards the orientation string in
// both scoping modes: it must be present and stay within the 2KB cap, since
// Claude Code (and some other clients) truncate server instructions at 2048
// bytes. A mode whose paragraph pushes it over would be silently cut off
// mid-sentence in the client.
func TestServerInstructions_WithinTruncationCap(t *testing.T) {
	for _, mode := range []scope.Mode{scope.ModeEnforced, scope.ModePassthrough, ""} {
		got := ServerInstructions(mode)
		if got == "" {
			t.Fatalf("mode %q: ServerInstructions must be non-empty", mode)
		}
		if len(got) > 2048 {
			t.Fatalf("mode %q: ServerInstructions is %d bytes, exceeds the 2048-byte truncation cap", mode, len(got))
		}
	}
}

// TestServerInstructions_ScopingParagraphMatchesMode: the isolation promise is
// the one thing the LLM must not be told wrongly. Enforced claims a private
// per-identity space; passthrough must claim the opposite, in as many words.
func TestServerInstructions_ScopingParagraphMatchesMode(t *testing.T) {
	enforced := ServerInstructions(scope.ModeEnforced)
	if !strings.Contains(enforced, "YOUR identity") {
		t.Fatalf("enforced instructions must state the per-user scoping: %s", enforced)
	}

	passthrough := ServerInstructions(scope.ModePassthrough)
	if strings.Contains(passthrough, "YOUR identity") {
		t.Fatalf("passthrough instructions must not promise per-user scoping: %s", passthrough)
	}
	if !strings.Contains(passthrough, "NO per-user isolation") {
		t.Fatalf("passthrough instructions must say isolation is absent: %s", passthrough)
	}

	// The zero mode is enforced everywhere else; instructions must agree.
	if ServerInstructions("") != enforced {
		t.Fatal("the zero Mode must produce the enforced instructions")
	}
}

// TestServerInstructions_StateTheMemoryHabits: this text IS the memory behavior
// of any agent driving this server unaided, so a habit that is not spelled out
// here simply does not happen — deleting a sentence silently turns the feature
// off rather than breaking anything. Both moments must therefore stay named in
// both modes: fetching context when work starts, and saving durable facts as
// they surface. The plugin's automatic capture does not relax this; it is a
// safety net under the agent's own curation, not a replacement for it (see the
// note on introParagraph).
func TestServerInstructions_StateTheMemoryHabits(t *testing.T) {
	for _, mode := range []scope.Mode{scope.ModeEnforced, scope.ModePassthrough} {
		got := ServerInstructions(mode)
		for _, want := range []string{
			"supermemory_get_profile",  // fetch context at the start of work
			"supermemory_add_memories", // save durable facts during work
			"Search before asking the user",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("mode %q: instructions must state the memory habit %q", mode, want)
			}
		}
	}
}
