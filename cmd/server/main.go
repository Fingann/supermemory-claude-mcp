package main

import (
	"log/slog"
	"os"
	"supermemory-mcp/internal/app"
)

func main() {
	if err := app.Run(); err != nil {
		slog.Error("server exited", "error", err)
		os.Exit(1)
	}
}
