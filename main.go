// Goat is a coding agent for the terminal; see the readme for how to use it. The code is
// under internal, starting with internal/app.
package main

import "github.com/azs06/goat/internal/app"

// version is set at build time with -ldflags "-X main.version=v1.2.3"; otherwise goat
// takes it from what Go records in the binary.
var version = ""

func main() { app.Main(version) }
