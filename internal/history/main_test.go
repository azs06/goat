package history

import (
	"testing"

	"github.com/azs06/goat/internal/testutil"
)

func TestMain(m *testing.M) { testutil.Main(m) }

// newWorkspace makes a new, empty workspace the working directory for the rest of the
// test, with no conversation going on in it.
func newWorkspace(t *testing.T) {
	t.Helper()
	testutil.Chdir(t, t.TempDir())
	previous := ActiveConversationID
	ActiveConversationID = ""
	t.Cleanup(func() { ActiveConversationID = previous })
}
