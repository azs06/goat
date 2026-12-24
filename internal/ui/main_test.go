package ui

import (
	"testing"

	"github.com/azs06/goat/internal/testutil"
)

// The tests complete a few of goat's own commands.
func TestMain(m *testing.M) {
	for _, cmd := range []Command{
		{Name: "clear", Usage: "/clear", Description: "Start a new conversation", Aliases: []string{"new", "reset"}},
		{Name: "effort", Usage: "/effort [level]", Description: "Pick how much the model reasons"},
		{Name: "model", Usage: "/model [name]", Description: "Pick the model"},
		{Name: "resume", Usage: "/resume", Description: "Swap back to the previous conversation"},
		{Name: "retry", Usage: "/retry", Description: "Send the last prompt again"},
		{Name: "undo", Usage: "/undo", Description: "Undo the latest file change"},
	} {
		Commands[cmd.Name] = cmd
	}
	testutil.Main(m)
}
