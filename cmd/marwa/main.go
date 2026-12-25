// Command marwa creates projects and modules. See package cli.
package main

import (
	"fmt"
	"os"

	"github.com/memran/marwa-go/cli"
)

func main() {
	if err := cli.Run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
