package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("🤖 HR Skills Platform - MCP Server")
		fmt.Println("===================================")
		fmt.Println()
		fmt.Println("Usage:")
		fmt.Println("  go run . hrserver     - Start HR MCP server")
		fmt.Println()
		fmt.Println("SkillMatch - HR Skills Platform MCP Server")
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
