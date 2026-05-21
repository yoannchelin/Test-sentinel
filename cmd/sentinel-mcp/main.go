package main

import (
	"fmt"
	"log"
	"os"

	"github.com/mark3labs/mcp-go/server"
	"github.com/sentinel/sentinel/internal/mcpserver"
	"github.com/sentinel/sentinel/internal/store"
)

func main() {
	dbPath := flag("--db")
	if dbPath == "" {
		fmt.Fprintln(os.Stderr, "Usage: sentinel-mcp --db <path/to/archaeo.db> [--repo <path>]")
		os.Exit(1)
	}

	db, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	s := mcpserver.New(db)
	log.SetOutput(os.Stderr) // MCP wire is stdout — logs must go to stderr

	if err := server.ServeStdio(s); err != nil {
		log.Fatalf("mcp serve: %v", err)
	}
}

func flag(name string) string {
	for i, a := range os.Args {
		if a == name && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
	}
	return ""
}
