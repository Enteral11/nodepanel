package main

import (
	"os"

	"github.com/Enteral11/nodepanel/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:]))
}
