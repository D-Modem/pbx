package main

// The tier 1 modules in this binary. To add or remove a module, change
// this list. Each import registers its module in an init function.
import (
	_ "github.com/D-Modem/pbx/modules/echo"
)
