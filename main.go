// Command doener archives a stack of discs, unattended.
package main

import (
	"fmt"
	"os"

	"github.com/sstark/doener/internal/cli"
)

func main() {
	if err := cli.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "doener:", err)
		os.Exit(1)
	}
}
