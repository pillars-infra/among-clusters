//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "this program is for Windows; on a Mac use Pillars.app, elsewhere use among-node")
	os.Exit(1)
}
