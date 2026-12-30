// Command attacker is a plugin's process after somebody got out of the language. The tests start it
// in the place of a real one.
//
//	attacker native <role>        locks itself like a real one, tries everything, and prints what worked
//	attacker grab <role>          locks itself, takes all the memory it can get, and prints how much
//	attacker crash <how> <role>   locks itself, and does something that ends a process
//	attacker lie <how> <role>     speaks to the server, and lies
package main

import (
	"fmt"
	"os"

	"github.com/zackpollard/firstline/internal/plugin/cage"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "native":
			native(os.Args[2])
			return
		case "grab":
			grab(os.Args[2])
			return
		case "crash":
			crash(os.Args[2], os.Args[3])
			return
		case "lie":
			if role, ok := cage.Named(os.Args[len(os.Args)-1]); ok && role.Seconds() > 0 {
				_ = cage.Lock(role) // so that the kernel counts its time
			}
			lie(os.Args[2])
			return
		}
	}
	fmt.Fprintln(os.Stderr, "attacker: native, grab, crash or lie")
	os.Exit(2)
}
