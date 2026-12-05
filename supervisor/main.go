// Command aviary-supervisor runs the Supervisor of an Aviary installation:
// the API that registers agents and talks to them over A2A, and what runs
// their turns in sandboxes of Agent Substrate.
package main

import "aviary/supervisor/internal/app"

func main() {
	app.Main()
}
