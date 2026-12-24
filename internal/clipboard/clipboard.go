// Package clipboard copies text to the system clipboard and reads images from it, with
// the tools each platform has.
package clipboard

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/azs06/goat/internal/terminal"
)

// Copy puts text on the clipboard with the platform's tool, or with the OSC 52 escape
// sequence, which most terminals (also over SSH) turn into a clipboard write. It returns
// the name of the one that did it.
func Copy(text string) (string, error) {
	for _, tool := range [][]string{{"pbcopy"}, {"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}, {"clip.exe"}} {
		if _, err := exec.LookPath(tool[0]); err != nil {
			continue
		}
		cmd := exec.Command(tool[0], tool[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return tool[0], nil
		}
	}
	if !terminal.StdinIsTerminal() {
		return "", errors.New("no clipboard tool found (pbcopy, wl-copy, xclip, xsel)")
	}
	fmt.Print("\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\a")
	return "the terminal", nil
}
