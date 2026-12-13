//go:build !windows

package main

import (
	"fmt"
	"os"
)

// This program only works on Windows. The stub exists so that the package can
// be checked and its logic tested on other systems.
func main() {
	fmt.Fprintln(os.Stderr, "Эта программа предназначена только для Windows.")
	os.Exit(1)
}
