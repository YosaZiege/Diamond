# DIAMOND — Project Bible

> **Local-first. Adaptive. Invisible.**  
> An LLM-powered learning layer that lives beside your editor and vault.

---

## Philosophy

Diamond runs on **your** hardware. No cloud subscriptions, no data sent to third parties, no internet required mid-session. Your Obsidian vault is the knowledge store; your Neovim is the cockpit; the external machine is the brain. Diamond is invisible when you don't need it, and immediately useful when you do.

Three principles:

| Principle | Meaning |
|-----------|---------|
| **Local-first** | Your notes stay in your Obsidian vault; only your prompts and study content are sent to the DeepSeek API. |
| **Adaptive** | Diamond tracks mastery per topic and automatically adjusts question difficulty. |
| **Invisible** | No UI to open. A keymap in Neovim, a float window with the answer, then back to work. |

---

## Network Architecture

```
┌─────────────────────────────┐        HTTPS
│   Main Machine              │ ─────────────────────────► ┌──────────────────────────┐
│   (Neovim + Obsidian + Web) │                             │  DeepSeek API            │
│                             │                             │  https://api.deepseek.com│
│   neovim/diamond.lua        │ ◄──────────────────────────►│  model: deepseek-chat    │
│   browser  →  http://:7332  │                             └──────────────────────────┘
└─────────────────────────────┘
```

---

## File Responsibilities

| File | Runs on | Purpose |
|------|---------|---------|
| `main.go` | External machine | Entry point; reads env vars, starts HTTP server |
| `internal/llm/client.go` | Server | Thin OpenAI-compatible `/chat/completions` client (DeepSeek) |
| `internal/adaptive/engine.go` | Server | Per-topic mastery tracking; persists to `progress.json` |
| `internal/store/store.go` | Server | Study sets, sources, notes, flashcards; persists to `diamond-store.json` |
| `internal/server/web.go` | Server | Study-app API endpoints + embedded web UI |
| `internal/server/server.go` | External machine | HTTP handlers for all Diamond API endpoints |
| `systemd/diamond.service` | External machine | Runs Diamond on boot, restarts on failure |
| `scripts/setup.sh` | Server | One-shot bootstrap (Go, build, systemd, UFW) |
| `neovim/diamond.lua` | Main machine | Neovim plugin; async `curl` → float window |
| `DIAMOND.md` | Vault root | This document |

---

## Vault Convention

### Study web app (port 7332 in the current user service)

Open `http://localhost:7332/`. The sidebar lists your Obsidian topic notes
(`01_Areas/<Area>/{concepts,procedures,references}/*.md`) — there is no separate
"set" concept. Create a note from the app with **+ New vault note** (writes the
correct frontmatter and section headings for that note type).

For each topic you can:

- **Edit the Obsidian note** in-app. Frontmatter is preserved; writes are
  guarded by an ETag so a note changed in Obsidian is never silently overwritten.
- **Add resources** — paste reference text or upload up to 12 PDF, Markdown, or
  text files per batch. Scanned PDFs are OCR'd automatically (English + French,
  up to 50 pages); the **Force OCR** option re-runs a PDF whose text layer is bad.
  Originals live in the vault-root `02_Resources/<Area>/`, named
  `<Title> -- <filename>`. One folder serves the whole area: files are linked
  to a title by prefix. Files placed there manually can be indexed from the
  topic's **Resources** panel. Unlinking a resource keeps the original file.
- **Generate useful flashcards** from the note plus its resources. The model
  decides how many source-backed cards are justified and keeps a source quote per
  card. Run it again to continue through later passages; a per-source button
  targets a single document.
- **Flag / improve** a card, revise it against its source, or edit/remove it.
  **Practice** has only **Done** and **Again**: Again goes to the end of the
  in-memory queue, and each visit starts the queue fresh.
- **Practice an entire area** from the sidebar (e.g. Backend) to combine all
  its topic cards with its existing Anki deck, deduplicated by question.
  **Generate across all topics** creates cards under each topic, not in another
  separate Backend set.
- **Practice existing Anki cards** by importing a vault deck (optionally using
  its cards as material for new questions). **Send to Anki** keeps a card
  long-term; after editing it, **Sync to Anki** updates that vault block and
  preserves its Anki ID.

Older Diamond sets created before the vault switch remain listed under the topic
list and can be attached to a vault note without losing their cards.

The vault root defaults to `~/Documents`; override with `DIAMOND_VAULT_DIR`.
Only existing `01_Areas/<Area>/flashcards/*-flashcards.md` decks are selectable,
and the Obsidian-to-Anki plugin handles the subsequent Anki sync and IDs.
The HTTP server binds to `127.0.0.1` by default; set `DIAMOND_HOST` explicitly
when running a server that must accept connections from another machine.

Place this file at the root of your Obsidian vault:

```
YourVault/
├── DIAMOND.md            ← this file
├── 01_Areas/
│   ├── Go/
│   ├── Algorithms/
│   ├── Systems/
│   └── Math/
├── 02_Resources/
├── 03_Projects/
└── 04_Archive/
```

Topic names you pass to Diamond (e.g. `DiamondQuiz Go channels`) should mirror the folder names under `01_Areas/`. This keeps your notes and learning progress aligned.

---

## Server Setup

### Requirements
- Any Linux / macOS machine with Go 1.22+
- A DeepSeek API key

### Steps

```bash
# 1. Clone the repo
git clone https://github.com/yosa/diamond.git
cd diamond

# 2. Set your DeepSeek key (and model) — see systemd/diamond.service or .env
export DIAMOND_LLM_KEY=sk-...

# 3. Build and run
go build -o diamond .
./diamond

# 4. Verify
curl http://localhost:7332/api/health
```

### Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `DIAMOND_LLM_URL` | `https://api.deepseek.com` | DeepSeek API endpoint |
| `DIAMOND_LLM_KEY` | *(empty)* | Your DeepSeek API key |
| `DIAMOND_MODEL` | `deepseek-chat` | Model to use |
| `DIAMOND_PORT` | `7331` | Diamond HTTP port |
| `DIAMOND_DATA_DIR` | `/var/lib/diamond` | Store + progress JSON location |

---

## Main Machine Setup (Neovim)

Add to your Neovim config (lazy.nvim example):

```lua
{
  dir = '~/Projects/diamond/neovim',  -- or wherever you cloned it
  name = 'diamond',
  config = function()
    require('diamond').setup({
      server = 'http://192.168.1.100:7331',  -- your external machine's IP
    })
  end,
}
```

Or manually in `init.lua`:
```lua
vim.opt.rtp:prepend('~/Projects/diamond/neovim')
require('diamond').setup({ server = 'http://192.168.1.100:7331' })
```

---

## Keymap Reference

| Keymap | Command | API Endpoint | Description |
|--------|---------|--------------|-------------|
| `<leader>de` | `:DiamondExplain` | `POST /api/explain` | Explain word under cursor or visual selection |
| `<leader>dq` | `:DiamondQuiz [topic]` | `POST /api/quiz/start` | Start an adaptive quiz on a topic |
| `<leader>dp` | `:DiamondProgress` | `GET /api/progress` | Show mastery across all topics |
| `<leader>dw` | `:DiamondWeakAreas` | `GET /api/weak-areas` | Show 5 weakest topics |
| `<leader>dh` | `:DiamondHealth` | `GET /api/health` | Ping server and LLM |
| — | `:DiamondAnswer <ans>` | `POST /api/quiz/answer` | Submit answer to active quiz question |
| — | `:DiamondEvaluate` | `POST /api/evaluate` | Evaluate a free-form answer |

All floats close with `q` or `<Esc>`.

---

## Adaptive Engine

Diamond tracks per-topic stats in `/var/lib/diamond/progress.json`.

**Mastery score** (0.0–1.0):
```
mastery = 0.4 × (all_correct / all_attempts) + 0.6 × (recent_correct / recent_10)
```
Recent answers are weighted more heavily so improvement (or regression) is reflected quickly.

**Difficulty mapping:**

| Mastery | Difficulty | Questions are... |
|---------|------------|-----------------|
| < 40% | `easy` | Definitions, basic usage |
| 40–75% | `medium` | Application, comparison |
| > 75% | `hard` | Edge cases, design tradeoffs |

**Weak areas** = topics sorted by mastery ascending (lowest first, top 5 shown).

New topics start at 0.5 mastery → `medium` difficulty until proven otherwise.

---

## API Reference

### `GET /api/health`
```json
{ "status": "ok", "llm": "ok" }
```

### `POST /api/explain`
```json
// Request
{ "topic": "Go channels", "context": "optional code", "level": "easy|medium|hard" }

// Response
{ "explanation": "...", "topic": "Go channels", "level": "medium", "mastery": 0.52 }
```

### `POST /api/evaluate`
```json
// Request
{ "topic": "closures", "question": "What is a closure?", "answer": "A function that..." }

// Response
{ "correct": true, "score": 0.9, "feedback": "...", "key_points": ["..."],
  "new_mastery": 0.61, "difficulty": "medium" }
```

### `POST /api/quiz/start`
```json
// Request
{ "topic": "recursion" }

// Response
{ "session_id": "a3f8b21c", "question": "...", "difficulty": "easy", "mastery": 0.3 }
```

### `POST /api/quiz/answer`
```json
// Request
{ "session_id": "a3f8b21c", "answer": "base case stops recursion when..." }

// Response
{ "correct": true, "feedback": "...", "score": 0.85,
  "new_mastery": 0.41, "difficulty": "medium",
  "done": false, "next_question": "..." }
```

### `GET /api/progress`
```json
{ "topics": [
    { "topic": "closures", "mastery": 0.72, "attempts": 14, "difficulty": "medium" }
  ]
}
```

### `GET /api/weak-areas`
```json
{ "weak_areas": [
    { "topic": "pointers", "mastery": 0.21, "difficulty": "easy" }
  ]
}
```

---

## Network Security

After running `setup.sh <MAIN_MACHINE_IP>`, UFW will:

```
ALLOW  from <MAIN_IP>  to any port 7331   # Diamond
DENY   in port 7331                        # block all others
```

If you use Tailscale instead of LAN, the machine's Tailscale IP is stable — use that as `MAIN_MACHINE_IP` and as the `server` in the Neovim plugin.

---

## Troubleshooting

| Symptom | Likely cause | Fix |
|---------|-------------|-----|
| `Diamond ✗ server unreachable` | Server not running | `systemctl start diamond` or check IP/port |
| `llm: unreachable` | DeepSeek key missing/invalid | Set `DIAMOND_LLM_KEY` and restart |
| Float says `Thinking...` forever | Request timed out (120s) | Model may be loading; wait or use a smaller model |
| `session not found` | Session expired or server restarted | Start a new quiz with `<leader>dq` |
| Mastery stuck at 0.5 | Only one attempt recorded | Play at least 3–5 questions per topic |
| Port 7331 refused | UFW blocking | Run setup.sh with your main machine IP |

---

## Future Extensions

- **Spaced repetition** — schedule review sessions based on forgetting curve  
- **Test-case runner** — submit code, run against hidden test cases, evaluate output  
- **Obsidian plugin** — right-click a note heading → explain / quiz  
- **Voice mode** — `whisper.cpp` for speech input, `piper` TTS for audio output  
- **Multi-model routing** — send code questions to one model, general questions to another
- **Vault indexing** — embed vault notes and use them as RAG context for explanations  
