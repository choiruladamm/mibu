// Command admin provides operational CLI commands for the Mibu backend.
package main

import (
	"fmt"
	"os"
)

const usageText = `mibu admin CLI

Usage:
  admin <command> [flags]

Commands will be added in upcoming auth issues (QA account provisioning, session revocation).
`

func main() {
	if _, err := fmt.Fprint(os.Stdout, usageText); err != nil {
		os.Exit(1)
	}
}
