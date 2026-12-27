// Package main starts the vortex command.
package main

import (
	"os"

	"github.com/vortex/vortex-cli/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}
