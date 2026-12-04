// Command aviary registers the agents of an Aviary installation and talks to
// them. Installed as kubectl-aviary on the PATH, it is also kubectl aviary.
package main

import (
	"os"

	"aviary/cli/internal/cmd"
)

func main() {
	os.Exit(cmd.Execute())
}
