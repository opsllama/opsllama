// Package main is the entry point for the opsllama CLI.
package main

import (
	"fmt"
	"os"

	"github.com/devops-thiago/opsllama/internal/cli"
)

func main() {
	if err := cli.NewRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
