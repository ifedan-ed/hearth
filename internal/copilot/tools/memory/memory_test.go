package memory

import (
	"strings"
	"testing"

	"hearth/internal/copilot/tool"
)

// TestMemoryHeldAfterOutsideText: update_memory writes at once in a turn
// that read only the person's own messages; once the turn has read
// anything else (or has no chat behind it), the memory waits for the
// person, shown whole.
func TestMemoryHeldAfterOutsideText(t *testing.T) {
	args := tool.Args{"memory": " Prefers metric units. "}
	if _, held := hold(&tool.Call{Args: args, Origin: tool.NewOrigin()}); held {
		t.Fatal("held in a turn that read only the person's words")
	}
	read := tool.NewOrigin()
	read.Outside = true
	p, held := hold(&tool.Call{Args: args, Origin: read})
	if !held || p.Summary != "Remember this" || len(p.Fields) != 1 || p.Fields[0].Value != "Prefers metric units." {
		t.Fatalf("after outside text: held %v, %+v", held, p)
	}
	if p, held := hold(&tool.Call{Args: tool.Args{"memory": ""}, Origin: read}); !held || p.Summary != "Clear the memory" {
		t.Fatalf("clearing after outside text: held %v, %+v", held, p)
	}
	if _, held := hold(&tool.Call{Args: args}); !held {
		t.Fatal("a call with no origin passed")
	}
	// Too long: Run refuses it, so there is nothing to confirm.
	if _, held := hold(&tool.Call{Args: tool.Args{"memory": strings.Repeat("x", Max+1)}, Origin: read}); held {
		t.Fatal("a memory that would be refused was held")
	}
}
