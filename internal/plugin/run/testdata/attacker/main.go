// Command attacker is a plugin's process after somebody got out of the language. The tests start it
// in the place of a real one.
//
//	attacker native        locks itself like a real one, tries everything, and prints what worked
//	attacker crash <how>   locks itself, and does something that ends a process
//	attacker lie <how>     speaks to the server, and lies
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "native":
			native()
			return
		case "crash":
			crash(os.Args[2])
			return
		case "lie":
			lie(os.Args[2])
			return
		}
	}
	fmt.Fprintln(os.Stderr, "attacker: native, crash or lie")
	os.Exit(2)
}
