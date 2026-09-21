package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Crewline - HR tool server (Go)")
		fmt.Println("==============================")
		fmt.Println()
		fmt.Println("Usage:")
		fmt.Println("  go run . hrserver     - Start the HR tool server (MCP-style HTTP JSON)")
		fmt.Println()
		fmt.Println("Crewline - Agentic HR Copilot")
		os.Exit(1)
	}

	switch os.Args[1] {
	case "hrserver":
		runHRMCPServer()
	default:
		fmt.Printf("Unknown command: %s\n", os.Args[1])
		fmt.Println("Use: hrserver")
		os.Exit(1)
	}
}
