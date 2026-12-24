package app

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

func commandPlan(ctx context.Context, c *config, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "on":
			c.planMode = true
		case "off":
			c.planMode = false
		default:
			return fmt.Errorf("use /plan, /plan on or /plan off")
		}
	} else {
		c.planMode = !c.planMode
	}
	if c.planMode {
		fmt.Println(ui.FormatNotice("Plan mode on: goat reads and plans but changes nothing. ") + style.Muted.Render("/plan again to let it make changes."))
	} else {
		fmt.Println(ui.FormatSuccess("Plan mode off: goat can change files and run commands again."))
	}
	return nil
}
