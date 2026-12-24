package main

import (
	"context"
	"fmt"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/ui"
)

func commandCodeMode(ctx context.Context, c *config, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "on":
			c.codeMode = true
		case "off":
			c.codeMode = false
		default:
			return fmt.Errorf("use /codemode, /codemode on or /codemode off")
		}
	} else {
		c.codeMode = !c.codeMode
	}
	if c.codeMode {
		fmt.Println(ui.FormatNotice("Code mode on: goat can batch tool calls in one run_code script. ") + style.Muted.Render("Scripts run inside goat, and a runaway one can still crash it; goat -c continues. /codemode again to turn it off."))
	} else {
		fmt.Println(ui.FormatSuccess("Code mode off: goat calls tools one at a time."))
	}
	return nil
}
