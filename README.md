# Diamond

A Go-based learning tool that connects an Obsidian vault, a browser study interface and Neovim. It supports study resources, flashcards and adaptive practice.

## Architecture

- `main.go`: HTTP server entry point
- `internal/server`: web interface and API
- `internal/store`: study data persistence
- `internal/adaptive`: mastery tracking
- `internal/llm`: OpenAI-compatible model client
- `neovim`: editor integration

## Development

Requires Go 1.22 or newer. From the repository root:

```sh
go mod download
go build ./...
go test ./...
```

See [DIAMOND.md](DIAMOND.md) for configuration, vault conventions and deployment. These commands are development checks, not a claim of verified test coverage.

## Privacy

Notes are stored locally, but AI features may send prompts and study content to the configured DeepSeek API. Do not submit confidential material without appropriate authorization. Keep API credentials outside Git and restrict access to the HTTP service.
