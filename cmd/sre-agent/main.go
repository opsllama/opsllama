// Package main is the entry point for the sre-agent CLI.
package main

import (
	"fmt"
	"os"

	"github.com/thiago-gonzaga/sre-agent/internal/cli"
)

func main() {
	if err := cli.NewRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
