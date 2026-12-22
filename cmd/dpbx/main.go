// Command dpbx is the D-PBX server.
//
// This is the first skeleton. It shows the modules that are in the
// binary. The call core comes in phase 1 of the roadmap
// (docs/details.md).
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/D-Modem/pbx/module"
)

func main() {
	list := flag.Bool("modules", false, "list the modules in this binary and stop")
	flag.Parse()
	if *list {
		printModules(os.Stdout)
		return
	}
	fmt.Fprintln(os.Stderr, "dpbx: the call core is not ready yet; use -modules")
	os.Exit(2)
}

// printModules writes one line for each registered module.
//
//   - w: where to write the list.
func printModules(w io.Writer) {
	for _, info := range module.List("") {
		fmt.Fprintf(w, "%-8s %s\n", info.Kind(), info.ID)
	}
}
