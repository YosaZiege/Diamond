package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/yosa/diamond/internal/server"
)

func main() {
	cfg := server.Config{
		LLMURL:   getenv("DIAMOND_LLM_URL", "https://api.deepseek.com"),
		APIKey:   getenv("DIAMOND_LLM_KEY", ""),
		Model:    getenv("DIAMOND_MODEL", "deepseek-chat"),
		Port:     getenv("DIAMOND_PORT", "7331"),
		DataDir:  getenv("DIAMOND_DATA_DIR", "/var/lib/diamond"),
		VaultDir: getenv("DIAMOND_VAULT_DIR", ""),
	}

	srv, err := server.New(cfg)
	if err != nil {
		log.Fatalf("failed to init server: %v", err)
	}

	// Keep model warm in RAM — no-op for external API providers
	go srv.KeepWarm(context.Background(), 25*time.Second)

	address := getenv("DIAMOND_HOST", "127.0.0.1") + ":" + cfg.Port
	log.Printf("Diamond server on %s | LLM: %s | Model: %s", address, cfg.LLMURL, cfg.Model)
	if err := http.ListenAndServe(address, srv); err != nil {
		log.Fatal(err)
	}
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
