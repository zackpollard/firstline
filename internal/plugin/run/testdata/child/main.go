// Command child is a plugin's process and nothing else, for the tests. They build it without cgo and
// without the race detector, because neither can be locked.
package main

import (
	"os"

	"github.com/zackpollard/firstline/internal/plugin/run"
)

func main() { os.Exit(run.Child(os.Args[2:])) }
