package main

import (
	"fmt"
	"os"
)

const version = "0.1.0-dev"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Printf("forkbox %s\n", version)
		return
	}
	fmt.Fprintf(os.Stderr, "forkbox %s — Millisecond CoW ephemeral workspace sandbox for coding agents\n", version)
	fmt.Fprintln(os.Stderr, "Usage: forkbox <fork|exec|diff|apply|drop|race|mcp|version>")
	if len(os.Args) <= 1 {
		os.Exit(2)
	}
}
