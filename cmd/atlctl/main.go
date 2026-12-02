package main

import (
	"os"

	"github.com/zinin/atlctl/internal/cli"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:]))
}
