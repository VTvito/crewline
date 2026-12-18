package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Crewline - tool server (Go)")
		fmt.Println("===========================")
		fmt.Println()
		fmt.Println("Usage:")
		fmt.Println("  go run . serve     - Start the tool server (MCP-style HTTP JSON)")
		fmt.Println()
		fmt.Println("Crewline - Agentic Staffing Copilot")
		os.Exit(1)
	}

	switch os.Args[1] {
	case "serve":
		runToolServer()
	default:
		fmt.Printf("Unknown command: %s\n", os.Args[1])
		fmt.Println("Use: serve")
		os.Exit(1)
	}
}
