-- Diamond — Persistent Learning AI Panel
-- Keymaps use <leader>k (Knowledge) prefix:
--
--   <leader>kn   register a new concept note (type: concept, status: draft)
--   <leader>kr   open today's raw inbox (02_Resources/raw-<date>.md)
--   <leader>kT   insert a PACER template block at the cursor
--   <leader>ko   organise the raw.md by PACER (classify + improve + file)
--   <leader>kc   open / focus chat
--   <leader>ke   explain word or visual selection
--   <leader>ks   Socratic code tutor (visual selection, stored context, or buffer)
--   <leader>kf   generate Anki flashcards from visual selection or stored context
--   <leader>kd   convert flashcard blocks to DELETE markers (no AI)
--   <leader>kF   improve flashcards to be more challenging (AI)
--   <leader>ki   improve selection/context as a learning note (markdown rewrite)
--   <leader>km   reformat buffer/selection as structured markdown
--   <leader>kp   optimal practice + exercise for a given topic
--   <leader>kx   generate a concrete example or code snippet
--   <leader>kt   knowledge tree for a concept / tool / keyword
--   <leader>kk   capture visual selection → persistent context (reuse across commands)
--
-- Context: <leader>kk stores a "slice" you select; all commands use it automatically
-- when not in visual mode. Press <leader>kk in normal mode to view/clear context.

local M        = {}

local config   = {
  server = os.getenv('DIAMOND_SERVER') or 'http://localhost:7332',
  vault  = vim.fn.expand('~/Documents'),
}

local SEP      = string.rep('─', 58)

local chat     = { buf = nil, win = nil }
local _context = ''

-- ── Text helpers ───────────────────────────────────────────────────────────────
local function wrap(text, w)
  local out = {}
  for block in (text .. '\n'):gmatch('(.-)\n') do
    if #block == 0 then
      table.insert(out, '')
    else
      while #block > w do
        local cut = block:sub(1, w):match('.*%s') or block:sub(1, w)
        table.insert(out, cut)
        block = block:sub(#cut + 1):gsub('^%s+', '')
      end
      if #block > 0 then table.insert(out, block) end
    end
  end
  return out
end

-- ── HTTP helpers ───────────────────────────────────────────────────────────────
local function post(path, data, cb)
  local out = {}
  vim.fn.jobstart(
    { 'curl', '-s', '-X', 'POST', '-H', 'Content-Type: application/json',
      '-d', vim.fn.json_encode(data), '--max-time', '120', config.server .. path },
    {
      stdout_buffered = true,
      on_stdout       = function(_, lines) out = lines end,
      on_exit         = function(_, code)
        if code ~= 0 then
          cb(nil, 'curl error ' .. code); return
        end
        local raw = table.concat(out, '')
        local ok, dec = pcall(vim.fn.json_decode, raw)
        if not ok then
          cb(nil, 'bad JSON: ' .. raw:sub(1, 120)); return
        end
        cb(dec, nil)
      end,
    }
  )
end

-- ── Chat buffer helpers ────────────────────────────────────────────────────────
local function buf_ok() return chat.buf ~= nil and vim.api.nvim_buf_is_valid(chat.buf) end
local function win_ok() return chat.win ~= nil and vim.api.nvim_win_is_valid(chat.win) end

local function buf_append(lines)
  if not buf_ok() then return end
  vim.api.nvim_set_option_value('modifiable', true, { buf = chat.buf })
  local n = vim.api.nvim_buf_line_count(chat.buf)
  vim.api.nvim_buf_set_lines(chat.buf, n, n, false, lines)
  if win_ok() then
    vim.api.nvim_win_set_cursor(chat.win, { vim.api.nvim_buf_line_count(chat.buf), 0 })
  end
end

-- Replaces the last "⏳ thinking..." line with the response + new separator + blank input line
local function finish_response(resp_lines)
  if not buf_ok() then return end
  vim.api.nvim_set_option_value('modifiable', true, { buf = chat.buf })
  local n   = vim.api.nvim_buf_line_count(chat.buf)
  local new = {}
  for _, l in ipairs(resp_lines) do table.insert(new, l) end
  table.insert(new, '')
  table.insert(new, SEP)
  table.insert(new, '')
  vim.api.nvim_buf_set_lines(chat.buf, n - 1, n, false, new)
  if win_ok() then
    local fc = vim.api.nvim_buf_line_count(chat.buf)
    vim.api.nvim_win_set_cursor(chat.win, { fc, 0 })
    if vim.api.nvim_get_current_win() == chat.win then vim.cmd('startinsert!') end
  end
end

local function chat_error(err)
  finish_response({ '**Error:** ' .. (err or 'unknown') })
end

-- ── Open / ensure chat panel ───────────────────────────────────────────────────
local function ensure_chat()
  if not buf_ok() then
    chat.buf = vim.api.nvim_create_buf(false, true)
    vim.api.nvim_buf_set_name(chat.buf, 'DiamondChat')
    vim.api.nvim_set_option_value('filetype', 'markdown', { buf = chat.buf })
    vim.api.nvim_set_option_value('buftype', 'nofile', { buf = chat.buf })
    vim.api.nvim_set_option_value('swapfile', false, { buf = chat.buf })
    vim.api.nvim_set_option_value('modifiable', true, { buf = chat.buf })
    vim.api.nvim_buf_set_lines(chat.buf, 0, -1, false, {
      '# Diamond',
      '',
      '  <CR>          send message',
      '  <leader>kn    new concept note (register)',
      '  <leader>kr    raw inbox (today)',
      '  <leader>kT    insert PACER template',
      '  <leader>ko    organise raw by PACER',
      '  <leader>ka    ask a question',
      '  <leader>ke    explain word / selection',
      '  <leader>ks    Socratic code tutor',
      '  <leader>kf    flashcards from selection / context',
      '  <leader>kd    convert flashcards to DELETE blocks',
      '  <leader>kF    improve flashcards (harder / better)',
      '  <leader>ki    improve selection / context (learning note)',
      '  <leader>km    reformat buffer as structured markdown',
      '  <leader>kp    optimal practice for a topic',
      '  <leader>kx    generate example or code snippet',
      '  <leader>kt    knowledge tree for a concept / tool',
      '  <leader>kk    capture selection → context  |  normal: view/clear',
      '',
      SEP,
      '',
    })
    vim.keymap.set('n', '<CR>', function() M._submit() end,
      { buffer = chat.buf, silent = true, desc = 'Diamond: send' })
  end

  if not win_ok() then
    local prev = vim.api.nvim_get_current_win()
    -- Use vnew so the new window starts with a blank buffer, not a copy of the
    -- current buffer. This prevents BufLeave autocmds (e.g. markdown template
    -- plugins) from firing on the user's file when we swap in the chat buffer.
    vim.cmd('noautocmd botright vnew')
    chat.win = vim.api.nvim_get_current_win()
    local tmp = vim.api.nvim_get_current_buf()
    vim.api.nvim_win_set_buf(chat.win, chat.buf)
    pcall(vim.api.nvim_buf_delete, tmp, { force = true })
    vim.api.nvim_win_set_width(chat.win, 62)
    vim.api.nvim_set_option_value('wrap',        true, { win = chat.win })
    vim.api.nvim_set_option_value('linebreak',   true, { win = chat.win })
    vim.api.nvim_set_option_value('winfixwidth', true, { win = chat.win })
    vim.api.nvim_set_current_win(prev)
  end
end

-- ── Visual selection helper ────────────────────────────────────────────────────
local function get_visual()
  local s  = vim.fn.getpos("'<")
  local e  = vim.fn.getpos("'>")
  local ls = vim.api.nvim_buf_get_lines(0, s[2] - 1, e[2], false)
  return table.concat(ls, '\n')
end

-- ── Submit handler (<CR> in chat buffer) ──────────────────────────────────────
function M._submit()
  if not buf_ok() then return end
  local count = vim.api.nvim_buf_line_count(chat.buf)
  local lines = vim.api.nvim_buf_get_lines(chat.buf, 0, count, false)

  local sep_i = 0
  for i = #lines, 1, -1 do
    if lines[i] == SEP then
      sep_i = i; break
    end
  end

  local raw = {}
  for i = sep_i + 1, #lines do table.insert(raw, lines[i]) end
  while #raw > 0 and raw[1] == '' do table.remove(raw, 1) end
  while #raw > 0 and raw[#raw] == '' do table.remove(raw) end
  if #raw == 0 then return end

  local msg = table.concat(raw, '\n')

  vim.api.nvim_set_option_value('modifiable', true, { buf = chat.buf })
  local display = { '**You:** ' .. raw[1] }
  for i = 2, #raw do table.insert(display, '         ' .. raw[i]) end
  table.insert(display, '')
  table.insert(display, '⏳ thinking...')
  vim.api.nvim_buf_set_lines(chat.buf, sep_i, count, false, display)
  if win_ok() then
    vim.api.nvim_win_set_cursor(chat.win, { vim.api.nvim_buf_line_count(chat.buf), 0 })
  end

  -- Automatically inject stored context if present
  local ctx_inject = _context ~= '' and ('\n\nContext I am studying:\n' .. _context) or ''
  post('/api/ask', { prompt = msg .. ctx_inject, filetype = '' }, function(data, err)
    vim.schedule(function()
      if err or not data then
        chat_error(err); return
      end
      finish_response(wrap(data.response or '(no response)', 58))
    end)
  end)
end

-- ── Explain ───────────────────────────────────────────────────────────────────
function M.explain()
  local mode = vim.fn.mode()
  local topic, ctx

  if mode:find('[vV]') then
    vim.cmd('normal! \027')
    topic = get_visual():gsub('%s+', ' '):sub(1, 200)
  else
    topic = vim.fn.expand('<cword>')
  end
  if topic == '' then
    vim.notify('Diamond: cursor on a word or select text', vim.log.levels.WARN); return
  end
  ctx = _context ~= '' and _context
      or table.concat(vim.api.nvim_buf_get_lines(0, 0, 50, false), '\n')

  ensure_chat()
  buf_append({ '', '**Explaining:** ' .. topic, '', '⏳ thinking...' })

  post('/api/explain', { topic = topic, context = ctx }, function(data, err)
    vim.schedule(function()
      if err or not data then
        chat_error(err); return
      end
      local resp = { '# ' .. (data.topic or topic), '' }
      for _, l in ipairs(wrap(data.explanation or '', 58)) do table.insert(resp, l) end
      finish_response(resp)
    end)
  end)
end

-- ── Socratic code tutor ────────────────────────────────────────────────────────
function M.send_code()
  local mode = vim.fn.mode()
  local ft   = vim.bo.filetype
  local code

  if mode:find('[vV]') then
    vim.cmd('normal! \027')
    local selection = get_visual()
    if _context ~= '' then
      code = _context .. '\n\n[Focused section]\n' .. selection
    else
      code = selection
    end
  elseif _context ~= '' then
    code = _context
  else
    code = table.concat(vim.api.nvim_buf_get_lines(0, 0, -1, false), '\n')
  end

  if code:match('^%s*$') then
    vim.notify('Diamond: nothing to ask about — select code, set context, or open a file',
      vim.log.levels.WARN); return
  end

  local prompt = vim.fn.input('Your question: ')
  if prompt == '' then return end

  local system_prompt = [[SYSTEM INSTRUCTION — YOU MUST FOLLOW THIS EXACTLY:
You are a Socratic programming tutor. Your job is to guide, never to solve.

ABSOLUTE RULES:
1. NEVER write a complete function or solution for the student.
2. NEVER output a code block longer than 1 line.
3. Ask ONE targeted question that nudges the student toward the insight.
4. Give ONE small hint — maximum 2 sentences.
5. Name ONE standard library, package, CLI tool, or built-in the student should explore.
   Say what it does in one sentence. Do NOT show how to use it.
6. On follow-up questions: give a slightly more concrete hint — still stop short of the solution.
7. Only reveal the full answer if the student says "give me the answer" or clearly demonstrates understanding.
8. Prefer pseudocode and plain English over real code.
9. End EVERY response with a question for the student.

Student's code:]]

  local snippet       = '```' .. ft .. '\n' .. code .. '\n```'
  local full          = system_prompt .. '\n\n' .. snippet .. '\n\nStudent question: ' .. prompt

  ensure_chat()
  buf_append({ '', '**You [Socratic]:** ' .. prompt, '', '⏳ thinking...' })

  post('/api/ask', { prompt = full, context = '', filetype = ft }, function(data, err)
    vim.schedule(function()
      if err or not data then
        chat_error(err); return
      end
      finish_response(wrap(data.response or '', 58))
    end)
  end)
end

-- ── Flashcards ─────────────────────────────────────────────────────────────────
-- Generates Anki-format cards (START/Basic/Back:/END) from selection or context.
-- Saves to vault: 01_Areas/<deck>/flashcards/<slug>-flashcards.md
function M.flashcards()
  local mode = vim.fn.mode()
  local text

  if mode:find('[vV]') then
    vim.cmd('normal! \027')
    text = get_visual()
  else
    text = _context
  end

  if text == '' then
    vim.notify('Diamond: select text or capture context first (<leader>kk)',
      vim.log.levels.WARN); return
  end

  local deck = vim.fn.input('Anki deck name: ')
  if deck == '' then return end
  local count_s = vim.fn.input('Number of cards [5]: ')
  local count   = tonumber(count_s) or 5

  local prompt  = string.format(
    [[Generate exactly %d Anki flashcards from the content below.

Use this EXACT format — no deviations, no extra text before the first START or after the last END:

START
Basic
<front: a clear, specific question that tests understanding>
Back:
<back: concise answer using bullet points; include a code block when the concept is code-related>
Tags: #%s #<relevant-tag>
END

(blank line between cards)

Rules:
- Questions test understanding, not rote memorization of wording
- Answers are scannable: bullets, short sentences, code only when helpful
- Each card covers exactly ONE concept
- If the content contains Obsidian audio embeds, keep them verbatim on the matching card side (Front or Back)
- Do NOT add any explanation, preamble, or numbering outside the START/END blocks

Content:
%s]],
    count,
    deck:lower():gsub('[%s]+', '-'),
    text
  )

  ensure_chat()
  buf_append({ '', '**Generating flashcards** — deck: ' .. deck, '', '⏳ thinking...' })

  post('/api/ask', { prompt = prompt, filetype = '' }, function(data, err)
    vim.schedule(function()
      if err or not data then
        chat_error(err); return
      end
      local cards_text = data.response or ''

      -- Save to vault
      local slug       = deck:lower():gsub('[^%w]+', '-'):gsub('%-$', '')
      local area_dir   = config.vault .. '/01_Areas/' .. deck .. '/flashcards'
      vim.fn.mkdir(area_dir, 'p')
      local path         = area_dir .. '/' .. slug .. '-flashcards.md'
      local header       = string.format(
        '---\ntags: [flashcards/%s, review/daily]\nanki-deck: %s\n---\n\nTARGET DECK: %s\n\n',
        deck:lower():gsub('[%s/]+', '/'), deck, deck)

      -- Append to existing file or create new with header
      local existing     = io.open(path, 'r')
      local write_header = true
      if existing then
        local content = existing:read('*a')
        existing:close()
        write_header = content == ''
      end

      local f     = io.open(path, 'a')
      local saved = false
      if f then
        if write_header then
          f:write(header)
        else
          f:write('\n---\n\n')
        end
        f:write(cards_text .. '\n')
        f:close()
        saved = true
      end

      -- Count generated cards for the summary line
      local n_cards = 0
      for _ in cards_text:gmatch('START') do n_cards = n_cards + 1 end

      local preview = {
        string.format('# Flashcards: %s  (%d cards)', deck, n_cards),
        '',
      }
      for front in cards_text:gmatch('START%s*\nBasic%s*\n([^\n]+)') do
        table.insert(preview, '• ' .. front)
      end
      table.insert(preview, '')
      table.insert(preview, saved and ('_Saved → ' .. path .. '_')
        or '_Could not write to vault_')
      finish_response(preview)
    end)
  end)
end

-- ── Detect note type from YAML frontmatter ────────────────────────────────────
local function note_type(buf)
  local lines = vim.api.nvim_buf_get_lines(buf, 0, 20, false)
  for _, l in ipairs(lines) do
    local t = l:match('^type:%s*(.-)%s*$')
    if t and t ~= '' then return t end
  end
  return 'note'
end

local FACTCHECK_RULES = [[
FACT-CHECKING:
- While rewriting, silently correct any factual errors, incomplete definitions, or misleading statements
- Every time you correct something wrong or missing, place an Obsidian callout IMMEDIATELY after the corrected line:
  > [!warning] Fact-check
  > **Was:** <what the original said or implied>
  > **Is:** <the correct version>
  > **Why:** <one sentence explaining the correction>
- Only add callouts for factual corrections, not style rewrites]]

local function improve_prompt(note_type_str, text)
  if note_type_str == 'pattern' then
    return string.format([[Rewrite the Spanish language pattern note below using EXACTLY these sections:

# Pattern
# Literal vs Actual
# Usage Context
# Variations & Responses
# Grammar Hook
# What still confuses me

STRICT RULES:
- Use ONLY these section headers — no additions
- Keep the Usage Context table with columns: Phrase | Register | When to use | When NOT to use
- Correct any wrong Spanish, mistranslations, or inaccurate grammar explanations
- "Grammar Hook": explain the actual grammatical structure precisely; prefer plain English over jargon
- Bold key Spanish terms with **term**
- Preserve YAML frontmatter exactly as-is
- Output ONLY the rewritten note — no preamble

%s

Note:
%s]], FACTCHECK_RULES, text)

  elseif note_type_str == 'procedural' then
    return string.format([[Rewrite the math/science procedural note below using EXACTLY these sections:

# What is it
# Why it exists
# Intuition (NOT formula)
# Whiteboard Derivation
# How do I use it
# Linked Exercises
# Common Traps
# What still confuses me

STRICT RULES:
- Use ONLY these section headers — no additions
- Use LaTeX for ALL mathematical expressions: inline $...$ for inline, $$...$$ for block
- Keep the Linked Exercises table: Exercise | Book Location | What it taught me | My solution
- Preserve all wikilinks and image embeds exactly as they appear
- "Intuition": plain English only — NO formulas — explain visually or via analogy
- "Common Traps": be mathematically specific about what breaks and why
- Preserve YAML frontmatter exactly as-is
- Output ONLY the rewritten note — no preamble

%s

Note:
%s]], FACTCHECK_RULES, text)

  else
    return string.format([[Rewrite the note below using EXACTLY these 6 sections with # headers:

# What is it
# Why does it exist
# When do I use it
# How do I use it
# What does it connect to
# What still confuses me

STRICT RULES:
- Use ONLY these 6 section headers — do NOT add any others
- For "# What does it connect to": copy the content EXACTLY as it appears in the original note, word for word
- Bold key terms with **term**
- Use bullet points for lists
- Keep language precise and scannable — cut filler sentences
- Preserve the YAML frontmatter exactly as-is
- Output ONLY the rewritten note — no preamble

%s

Note:
%s]], FACTCHECK_RULES, text)
  end
end

-- ── Improve note — rewrites buffer/selection directly ─────────────────────────
-- Detects note type from frontmatter and applies the matching prompt.
-- Output goes back into the buffer, NOT the chat panel.
function M.improve()
  local mode       = vim.fn.mode()
  local buf        = vim.api.nvim_get_current_buf()
  local text, s_ln, e_ln

  if mode:find('[vV]') then
    vim.cmd('normal! \027')
    local s = vim.fn.getpos("'<")
    local e = vim.fn.getpos("'>")
    s_ln    = s[2] - 1  -- 0-indexed start
    e_ln    = e[2]      -- exclusive end
    text    = get_visual()
  else
    s_ln = 0
    e_ln = -1
    text = table.concat(vim.api.nvim_buf_get_lines(buf, 0, -1, false), '\n')
  end

  if text:match('^%s*$') then
    vim.notify('Diamond: nothing to improve', vim.log.levels.WARN); return
  end

  local ntype  = note_type(buf)
  local prompt = improve_prompt(ntype, text)
  vim.notify('Diamond: improving ' .. ntype .. ' note…', vim.log.levels.INFO)

  post('/api/ask', { prompt = prompt, filetype = 'markdown' }, function(data, err)
    vim.schedule(function()
      if err or not data then
        vim.notify('Diamond: ' .. (err or 'error'), vim.log.levels.ERROR); return
      end
      if not vim.api.nvim_buf_is_valid(buf) then return end
      local new_lines = vim.split(data.response or '', '\n', { plain = true })
      vim.api.nvim_set_option_value('modifiable', true, { buf = buf })
      vim.api.nvim_buf_set_lines(buf, s_ln, e_ln, false, new_lines)
      vim.notify('Diamond: note improved ✓', vim.log.levels.INFO)
    end)
  end)
end

-- ── Generate example / code snippet ───────────────────────────────────────────
-- Takes the selection or context and produces a minimal illustrative example.
function M.example()
  local mode = vim.fn.mode()
  local ft   = vim.bo.filetype
  local text

  if mode:find('[vV]') then
    vim.cmd('normal! \027')
    text = get_visual()
  else
    text = _context
  end

  if text == '' then
    vim.notify('Diamond: select text or set context first (<leader>kk)',
      vim.log.levels.WARN); return
  end

  local buf    = vim.api.nvim_get_current_buf()
  local ntype  = note_type(buf)
  local prompt

  if ntype == 'pattern' then
    prompt = [[Generate ONE concrete usage example for the Spanish pattern below.

Rules:
- Write a short natural dialogue (2-4 exchanges) that uses the pattern in context
- Label each line with the speaker: **A:** / **B:**
- After the dialogue, add one line: _Setting: <where this conversation happens>_
- Use only vocabulary appropriate to the register shown in the note
- No grammar explanations — the example speaks for itself
- Start directly with the dialogue

Pattern:
]] .. text

  elseif ntype == 'procedural' then
    prompt = [[Generate ONE fully worked example for the math/science concept below.

Rules:
- Pick a concrete, realistic problem (not trivial, not overly complex)
- Show each step clearly, numbered
- Use LaTeX for ALL math: inline $...$ and block $$...$$
- After the solution, add one line: _Key insight: <what makes this example instructive>_
- No lengthy preamble — start with "**Problem:**" directly

Concept:
]] .. text

  else
    local lang_hint = ft ~= '' and ('Prefer ' .. ft .. ' for any code. ') or ''
    prompt = lang_hint .. [[Generate ONE minimal, concrete example that illustrates the concept below.

Rules:
- Programming concept → short self-contained code snippet, real and runnable, with brief inline comments
- Theoretical concept → a real-world analogy in 2-3 sentences
- No lengthy explanations — the example should be self-evident
- Wrap code in a proper markdown code block with the language tag
- Start directly with the example — no preamble like "Here is an example:"

Concept:
]] .. text
  end

  ensure_chat()
  buf_append({ '', '**Generating example...**', '', '⏳ thinking...' })

  post('/api/ask', { prompt = prompt, filetype = ft }, function(data, err)
    vim.schedule(function()
      if err or not data then
        chat_error(err); return
      end
      finish_response(wrap(data.response or '', 58))
    end)
  end)
end

-- ── Capture visual selection → persistent context ──────────────────────────────
-- In visual mode: store selection as _context (reused by all commands).
-- In normal mode: show or clear the current context.
function M.capture_context()
  local mode = vim.fn.mode()

  if mode:find('[vV]') then
    vim.cmd('normal! \027')
    _context = get_visual()
    local preview = _context:sub(1, 72):gsub('\n', ' ')
    vim.notify('Diamond context set: "' .. preview .. (#_context > 72 and '...' or '') .. '"',
      vim.log.levels.INFO)
    return
  end

  -- Normal mode: show or clear
  if _context == '' then
    vim.notify('Diamond: no context — select text and press <leader>kk', vim.log.levels.INFO)
  else
    local preview = _context:sub(1, 72):gsub('\n', ' ')
    local choice  = vim.fn.confirm(
      'Context: "' .. preview .. '..."\n\nClear it?',
      '&Yes\n&No', 2)
    if choice == 1 then
      _context = ''
      vim.notify('Diamond: context cleared', vim.log.levels.INFO)
    end
  end
end

-- ── Ask — simple Google-like question ─────────────────────────────────────────
function M.ask()
  local prompt = vim.fn.input('Ask: ')
  if prompt == '' then return end

  ensure_chat()
  buf_append({ '', '**Q:** ' .. prompt, '', '⏳ thinking...' })

  local ctx_inject = _context ~= '' and ('\n\nContext:\n' .. _context) or ''
  post('/api/ask', { prompt = prompt .. ctx_inject, filetype = '' }, function(data, err)
    vim.schedule(function()
      if err or not data then chat_error(err); return end
      finish_response(wrap(data.response or '', 58))
    end)
  end)
end

-- ── Knowledge tree ────────────────────────────────────────────────────────────
-- Given a keyword (e.g. "git", "git branch", "TCP/IP"), produces a structured
-- breakdown: what it is, why it was built, its usefulness, and its parts.
function M.tree()
  local keyword = vim.fn.input('Concept / tool: ')
  if keyword == '' then return end

  local prompt = string.format([[Build a knowledge tree for: "%s"

Use EXACTLY this structure with these markdown headers — no other sections:

## What is it
One clear sentence defining it. No fluff.

## Why was it built
The original problem or motivation that led to its creation. 2-4 sentences.

## Why is it useful
The practical value today — what problem it solves for a practitioner. 2-4 sentences.

## Parts / Components
A tree breakdown of its key parts, sub-commands, layers, or concepts.
Use indented bullet points to show hierarchy. Each item: name in **bold** followed by a dash and one-sentence description.
Example format:
- **core concept**  — what it does
  - **sub-part**    — what it does
  - **sub-part**    — what it does
- **another part**  — what it does

Rules:
- Be concrete and specific to "%s" — no generic filler
- Use the Parts section to make the tree genuinely navigable (include at least 5 parts)
- Output ONLY the 4 sections above — no preamble, no "Here is the tree:" intro]], keyword, keyword)

  ensure_chat()
  buf_append({ '', '**Knowledge tree:** ' .. keyword, '', '⏳ thinking...' })

  post('/api/ask', { prompt = prompt, filetype = 'markdown' }, function(data, err)
    vim.schedule(function()
      if err or not data then chat_error(err); return end
      local resp = { '# ' .. keyword, '' }
      for _, l in ipairs(vim.split(data.response or '', '\n', { plain = true })) do
        table.insert(resp, l)
      end
      finish_response(resp)
    end)
  end)
end

-- ── Markdown format — rewrites buffer/selection as structured markdown ─────────
function M.markdown()
  local mode = vim.fn.mode()
  local buf  = vim.api.nvim_get_current_buf()
  local text, s_ln, e_ln

  if mode:find('[vV]') then
    vim.cmd('normal! \027')
    local s = vim.fn.getpos("'<")
    local e = vim.fn.getpos("'>")
    s_ln    = s[2] - 1
    e_ln    = e[2]
    text    = get_visual()
  else
    s_ln = 0
    e_ln = -1
    text = table.concat(vim.api.nvim_buf_get_lines(buf, 0, -1, false), '\n')
  end

  if text:match('^%s*$') then
    vim.notify('Diamond: nothing to format', vim.log.levels.WARN); return
  end

  local prompt = [[Rewrite the following content as well-structured markdown.

Rules:
- Add proper heading hierarchy (# ## ###) based on the content structure
- Use bullet points, numbered lists, code blocks, and tables where appropriate
- Fix inconsistent indentation, spacing, and formatting
- Wrap code snippets in fenced code blocks with language tags when obvious
- Preserve any YAML frontmatter (lines between --- markers) exactly as-is
- Output ONLY the reformatted markdown — no preamble

Content:
]] .. text

  vim.notify('Diamond: formatting markdown…', vim.log.levels.INFO)

  post('/api/ask', { prompt = prompt, filetype = 'markdown' }, function(data, err)
    vim.schedule(function()
      if err or not data then
        vim.notify('Diamond: ' .. (err or 'error'), vim.log.levels.ERROR); return
      end
      if not vim.api.nvim_buf_is_valid(buf) then return end
      local new_lines = vim.split(data.response or '', '\n', { plain = true })
      vim.api.nvim_set_option_value('modifiable', true, { buf = buf })
      vim.api.nvim_buf_set_lines(buf, s_ln, e_ln, false, new_lines)
      vim.notify('Diamond: markdown formatted ✓', vim.log.levels.INFO)
    end)
  end)
end

-- ── Practice — optimal exercise + why for a given topic ────────────────────────
function M.practice()
  local topic = vim.fn.input('Topic: ')
  if topic == '' then return end

  local prompt = string.format([[I want to learn: "%s"

Tell me:
1. What is the single most effective type of practice for this topic?
2. Why is this practice optimal for mastery? (2-3 sentences)
3. Give me a concrete, actionable exercise I can do right now — with clear steps
   or structure.

Rules:
- Be specific to "%s" — no generic advice
- If it is a hands-on skill (coding, math, CLI tools), make the exercise procedural
  with clear steps
- If it is a conceptual topic, suggest a thought experiment or comparison exercise
- If it is syntax/API/reference knowledge, suggest a retrieval-drill or cheat-sheet
  exercise
- Keep the exercise self-contained — I should be able to start immediately]], topic, topic)

  ensure_chat()
  buf_append({ '', '**Practice plan for:** ' .. topic, '', '⏳ thinking...' })

  post('/api/ask', { prompt = prompt, filetype = '' }, function(data, err)
    vim.schedule(function()
      if err or not data then
        chat_error(err); return
      end
      local resp = { '# ' .. topic, '' }
      for _, l in ipairs(vim.split(data.response or '', '\n', { plain = true })) do
        table.insert(resp, l)
      end
      finish_response(resp)
    end)
  end)
end

-- ── Delete flashcards — converts START/END blocks to DELETE markers ────────────
-- Pure string transform, no AI.  Select with visual mode or run on full buffer.
function M.delete_flashcards()
  local mode = vim.fn.mode()
  local buf  = vim.api.nvim_get_current_buf()
  local text, s_ln, e_ln

  if mode:find('[vV]') then
    vim.cmd('normal! \027')
    local s = vim.fn.getpos("'<")
    local e = vim.fn.getpos("'>")
    s_ln    = s[2] - 1
    e_ln    = e[2]
    text    = get_visual()
  else
    s_ln = 0
    e_ln = -1
    text = table.concat(vim.api.nvim_buf_get_lines(buf, 0, -1, false), '\n')
  end

  local pattern = "START\n.-<!%-%-ID:%s*(%d+)%-%->.-END"
  local count = 0
  local result = text:gsub(pattern, function(id)
    count = count + 1
    return "DELETE\n<!--ID: " .. id .. "-->"
  end)

  if count == 0 then
    vim.notify('Diamond: no flashcard blocks found', vim.log.levels.WARN); return
  end

  local new_lines = vim.split(result, '\n', { plain = true })
  vim.api.nvim_set_option_value('modifiable', true, { buf = buf })
  vim.api.nvim_buf_set_lines(buf, s_ln, e_ln, false, new_lines)
  vim.notify('Diamond: ' .. count .. ' flashcards marked for deletion', vim.log.levels.INFO)
end

-- ── Improve flashcards — sends cards to LLM to make them harder / better ───────
function M.improve_flashcards()
  local mode = vim.fn.mode()
  local buf  = vim.api.nvim_get_current_buf()
  local text, s_ln, e_ln

  if mode:find('[vV]') then
    vim.cmd('normal! \027')
    local s = vim.fn.getpos("'<")
    local e = vim.fn.getpos("'>")
    s_ln    = s[2] - 1
    e_ln    = e[2]
    text    = get_visual()
  else
    s_ln = 0
    e_ln = -1
    text = table.concat(vim.api.nvim_buf_get_lines(buf, 0, -1, false), '\n')
  end

  local pattern = "START\n.-<!%-%-ID:%s*(%d+)%-%->.-END"
  local count = 0
  text:gsub(pattern, function() count = count + 1 end)

  if count == 0 then
    vim.notify('Diamond: no flashcard blocks found', vim.log.levels.WARN); return
  end

  local prompt = string.format([[The text below contains %d Anki flashcard blocks (START/Basic/.../END).
Improve each one:
- Make questions test deeper understanding, not surface recall
- Add concrete examples, edge cases, or counterexamples to answers
- Flesh out thin answers — be thorough but concise
- Keep the exact format: START\nBasic\n<question>\nBack:\n<answer>\nTags:\n<!--ID: NNN-->\nEND
- Do NOT modify anything outside the flashcard blocks
- Return the ENTIRE text — non-flashcard portions unchanged

Text:
%s]], count, text)

  vim.notify('Diamond: improving ' .. count .. ' flashcards…', vim.log.levels.INFO)

  post('/api/ask', { prompt = prompt, filetype = '' }, function(data, err)
    vim.schedule(function()
      if err or not data then
        vim.notify('Diamond: ' .. (err or 'error'), vim.log.levels.ERROR); return
      end
      if not vim.api.nvim_buf_is_valid(buf) then return end
      local new_lines = vim.split(data.response or '', '\n', { plain = true })
      vim.api.nvim_set_option_value('modifiable', true, { buf = buf })
      vim.api.nvim_buf_set_lines(buf, s_ln, e_ln, false, new_lines)
      vim.notify('Diamond: ' .. count .. ' flashcards improved', vim.log.levels.INFO)
    end)
  end)
end

-- ── Open / focus chat ──────────────────────────────────────────────────────────
function M.open()
  ensure_chat()
  if win_ok() then
    vim.api.nvim_set_current_win(chat.win)
    vim.api.nvim_win_set_cursor(chat.win, { vim.api.nvim_buf_line_count(chat.buf), 0 })
    vim.cmd('startinsert!')
  end
end

-- ── New concept note — register a concept in <area>/concepts/ ────────────────
function M.new_note()
  local title = vim.fn.input('Concept name: ')
  if title == '' then
    vim.notify('Diamond: cancelled', vim.log.levels.INFO); return
  end
  title = title:gsub('[/\\:*?"<>|%s]+', ' '):gsub('^%s+', ''):gsub('%s+$', '')

  local base = config.vault .. '/01_Areas'
  local areas = {}
  local ph = io.popen('ls -d ' .. vim.fn.shellescape(base) .. '/*/ 2>/dev/null')
  if ph then
    for dir in ph:lines() do
      local a = dir:gsub('^.*/([^/]+)/$', '%1')
      if a ~= '' then table.insert(areas, a) end
    end
    ph:close()
  end

  local area
  if #areas == 0 then
    area = vim.fn.input('Area (e.g. Go): ')
  else
    area = vim.fn.input('Area (' .. table.concat(areas, '/') .. '): ')
  end
  area = area:gsub('^%s+', ''):gsub('%s+$', '')
  if area == '' then
    vim.notify('Diamond: cancelled', vim.log.levels.INFO); return
  end

  local area_dir = base .. '/' .. area .. '/concepts'
  vim.fn.mkdir(area_dir, 'p')
  local path = area_dir .. '/' .. title .. '.md'
  if vim.fn.filereadable(path) == 1 then
    vim.notify('Diamond: note already exists: ' .. path, vim.log.levels.WARN); return
  end

  local today = os.date('%Y-%m-%d')
  local body = table.concat({
    '---',
    'id: ' .. title,
    'aliases: []',
    'tags: []',
    'type: concept',
    'area: ' .. area,
    'date: ' .. today,
    'status: draft',
    'source: ',
    'audio: []',
    '---',
    '',
    '# What is it',
    '',
    '# Why does it exist',
    '',
    '# When do I use it',
    '',
    '# How do I use it',
    '',
    '# What does it connect to',
    '',
    '# What still confuses me',
    '',
  }, '\n')

  vim.fn.writefile(vim.split(body, '\n', { plain = true }), path)
  vim.cmd('edit ' .. vim.fn.fnameescape(path))
  vim.notify('Diamond: new concept → ' .. path, vim.log.levels.INFO)
end

-- ── Raw inbox — collect first, organise later ─────────────────────────────────
function M.raw()
  local date = os.date('%Y-%m-%d')
  local path = config.vault .. '/02_Resources/raw-' .. date .. '.md'
  if vim.fn.filereadable(path) == 0 then
    vim.fn.mkdir(vim.fn.fnamemodify(path, ':h'), 'p')
    local seed = {
      '# RAW — ' .. date,
      '',
      string.format('> %s', "Collect first, organise later. Consume only what you digest."),
      '',
      '## Capture log',
      '',
      '<!-- paste raw notes below, then promote the good ones -->',
      '',
      '---',
      '',
      '## Organise into',
      string.format('| Type | Use when | Template |'),
      string.format('|------|----------|----------|'),
      string.format('| Procedural | how to do it (steps) | `_procedural_template.md` |'),
      string.format('| Analogus | map new idea to a familiar one | `_analogy_template.md` |'),
      string.format('| Conceptual | deep understanding of a concept | `_note_template.md` |'),
      string.format('| Evidence | verified claim + source | `_evidence_template.md` |'),
      string.format('| Reference | minor info worth memorising | `_reference_template.md` |'),
      '',
    }
    vim.fn.writefile(seed, path)
  end
  vim.cmd('edit ' .. vim.fn.fnameescape(path))
  vim.notify('Diamond: raw inbox → ' .. path, vim.log.levels.INFO)
end

-- ── Insert a PACER template block at the cursor ───────────────────────────────
function M.template()
  local blocks = {
    procedural = {
      '# What is it', '', '# Why it exists', '', '# How do I use it', '',
      '# Linked Exercises', '', '# Common Traps', '', '# What still confuses me', '',
    },
    analogy = {
      '# <New concept>', '', '## It\'s like...', '', '## How the parts map', '',
      '## Where the analogy breaks', '', '## When to use the analogy', '',
      '## What still confuses me', '',
    },
    conceptual = {
      '# What is it', '', '# Why does it exist', '', '# When do I use it', '',
      '# How do I use it', '', '# What does it connect to', '',
      '# What still confuses me', '',
    },
    evidence = {
      '# <Claim>', '', '## Evidence (source)', '', '## Why it\'s true', '',
      '## Limits / counterexample', '', '## Further reading', '',
    },
    reference = {
      '# <Short name — minor info worth memorising>', '', '## What', '',
      '## Quick use', '', '## Gotchas', '', '## See also', '',
    },
  }
  local sel = vim.fn.input('Template (p/a/c/e/r or full name): ')
  sel = sel:lower():gsub('^%s+', ''):gsub('%s+$', '')
  local key = ({ p = 'procedural', a = 'analogy', c = 'conceptual', e = 'evidence', r = 'reference' })[sel]
    or sel
  local lines = blocks[key]
  if not lines then
    vim.notify('Diamond: unknown template: ' .. sel, vim.log.levels.WARN); return
  end
  local row = vim.api.nvim_win_get_cursor(0)[1]
  vim.api.nvim_buf_set_lines(0, row - 1, row - 1, false, lines)
  vim.notify('Diamond: inserted ' .. key .. ' template', vim.log.levels.INFO)
end

-- ── Organise raw.md by PACER — classify, improve, file each entry ─────────────
function M.organize()
  local startwin = vim.api.nvim_get_current_win()
  local text = table.concat(vim.fn.getline(1, '$'), '\n')
  if text:match('^%s*$') then
    vim.notify('Diamond: nothing to organise in this buffer', vim.log.levels.WARN); return
  end
  local area = vim.fn.input('Area (e.g. React): ')
  area = area:gsub('^%s+', ''):gsub('%s+$', '')
  if area == '' then return end

  local prompt = [[
You are Diamond, a knowledge organiser. You are given raw, unprocessed learning notes.

CLASSIFY every distinct piece of information into EXACTLY ONE of these PACER types:
- procedural   : how to do something (steps, recipes, setup, commands)
- analogy       : a new idea explained by mapping it onto something familiar
- conceptual    : a core concept — what it is, why it exists, when/how to use it
- evidence      : a factual claim supported by evidence/source
- reference     : minor factual info worth memorising (definitions, syntax, flags)

For EACH piece:
- give it a short, specific title
- REWRITE it into the matching structure below (those section headers only)
- while rewriting, silently correct errors; when you do, add this callout right after the corrected line:
  > [!warning] Fact-check
  > **Was:** <what the original said>
  > **Is:** <the correct version>
  > **Why:** <one sentence>
- be precise and scannable; drop filler

Structures per type (use ONLY these headers):
procedural:  # What is it | # Why it exists | # How do I use it | # Linked Exercises | # Common Traps | # What still confuses me
conceptual:  # What is it | # Why does it exist | # When do I use it | # How do I use it | # What does it connect to | # What still confuses me
analogy:     # <name> | ## It's like... | ## How the parts map | ## Where the analogy breaks | ## When to use the analogy | ## What still confuses me
evidence:    # <claim> | ## Evidence (source) | ## Why it's true | ## Limits / counterexample | ## Further reading
reference:   # <name> | ## What | ## Quick use | ## Gotchas | ## See also

Reply ONLY with a JSON object, no markdown fences, no prose:
{"notes":[{"type":"procedural","title":"...","body":"..."}]}
where body is the full markdown of the entry (headers + content + callouts).

RAW NOTES:
]] .. text

  ensure_chat()
  buf_append({ '', '**Organising — area: ' .. area, '', '⏳ thinking...' })
  post('/api/ask', { prompt = prompt, filetype = '' }, function(data, err)
    vim.schedule(function()
      if err or not data then chat_error(err); return end
      local raw = data.response or ''
      local a = raw:find('{')
      local b
      for i = #raw, 1, -1 do if raw:sub(i, i) == '}' then b = i; break end end
      local notes = {}
      if a and b and b > a then
        local ok, dec = pcall(vim.fn.json_decode, raw:sub(a, b))
        if ok and type(dec) == 'table' and type(dec.notes) == 'table' then
          notes = dec.notes
        end
      end
      if #notes == 0 then
        chat_error('could not parse organise result: ' .. raw:sub(1, 120)); return
      end
      local created = {}
      for _, n in ipairs(notes) do
        local typ = (type(n.type) == 'string' and n.type:lower()) or 'conceptual'
        local sub = 'concepts' -- always file under <area>/concepts/; type captured in frontmatter
        local title = (type(n.title) == 'string' and n.title) or ''
        title = title:gsub('[/\\:*?"<>|%s]+', ' '):gsub('^%s+', ''):gsub('%s+$', '')
        if title == '' then title = 'note-' .. tostring(#created + 1) end
        local dir = config.vault .. '/01_Areas/' .. area .. '/' .. sub
        vim.fn.mkdir(dir, 'p')
        local path = dir .. '/' .. title .. '.md'
        local body = (type(n.body) == 'string' and n.body) or ''
        local fm = table.concat({
          '---', 'id: ' .. title, 'aliases: []', 'tags: []',
          'type: ' .. typ, 'area: ' .. area, 'date: ' .. os.date('%Y-%m-%d'),
          'status: organised', 'source: ', 'audio: []', '---', '',
        }, '\n')
        vim.fn.writefile(vim.split(fm .. '\n' .. body, '\n', { plain = true }), path)
        table.insert(created, { path = path, type = typ })
      end
      local preview = { string.format('# Organised %d notes → %s', #created, area), '' }
      for _, c in ipairs(created) do
        table.insert(preview, string.format('- `%s`  %s', c.type, c.path))
      end
      finish_response(preview)
      if created[1] and vim.api.nvim_win_is_valid(startwin) then
        vim.api.nvim_set_current_win(startwin)
        pcall(vim.cmd, 'edit ' .. vim.fn.fnameescape(created[1].path))
      end
    end)
  end)
end

-- ── Setup ──────────────────────────────────────────────────────────────────────
function M.setup(opts)
  opts = opts or {}
  if opts.server and not os.getenv('DIAMOND_SERVER') then config.server = opts.server end
  if opts.vault then config.vault = vim.fn.expand(opts.vault) end

  vim.api.nvim_create_user_command('Diamond', function() M.open() end, {})
  vim.api.nvim_create_user_command('DiamondExplain', function() M.explain() end, { range = true })
  vim.api.nvim_create_user_command('DiamondSocratic', function() M.send_code() end, { range = true })
  vim.api.nvim_create_user_command('DiamondFlash',     function() M.flashcards()       end, { range = true })
  vim.api.nvim_create_user_command('DiamondDeleteFlashcard',    function() M.delete_flashcards()   end, { range = true })
  vim.api.nvim_create_user_command('DiamondImproveFlashcard',  function() M.improve_flashcards()  end, { range = true })
  vim.api.nvim_create_user_command('DiamondImprove',    function() M.improve()         end, { range = true })
  vim.api.nvim_create_user_command('DiamondMarkdown',  function() M.markdown()        end, { range = true })
  vim.api.nvim_create_user_command('DiamondExample',   function() M.example()         end, { range = true })
  vim.api.nvim_create_user_command('DiamondContext', function() M.capture_context() end, { range = true })
  vim.api.nvim_create_user_command('DiamondAsk',     function() M.ask()             end, {})
  vim.api.nvim_create_user_command('DiamondTree',    function() M.tree()            end, {})
  vim.api.nvim_create_user_command('DiamondPractice', function() M.practice()        end, {})
  vim.api.nvim_create_user_command('DiamondNew', function() M.new_note() end, {})
  vim.api.nvim_create_user_command('DiamondRaw', function() M.raw() end, {})
  vim.api.nvim_create_user_command('DiamondTemplate', function() M.template() end, {})
  vim.api.nvim_create_user_command('DiamondOrganize', function() M.organize() end, {})

  vim.keymap.set('n', '<leader>kc', M.open, { desc = 'Diamond: chat', silent = true })
  vim.keymap.set('n', '<leader>ka', M.ask,  { desc = 'Diamond: ask',  silent = true })
  vim.keymap.set({ 'n', 'v' }, '<leader>ke', M.explain, { desc = 'Diamond: explain', silent = true })
  vim.keymap.set({ 'n', 'v' }, '<leader>ks', M.send_code, { desc = 'Diamond: Socratic tutor', silent = true })
  vim.keymap.set({ 'n', 'v' }, '<leader>kf', M.flashcards, { desc = 'Diamond: flashcards',            silent = true })
  vim.keymap.set({ 'n', 'v' }, '<leader>kd', M.delete_flashcards,  { desc = 'Diamond: delete flashcards',   silent = true })
  vim.keymap.set({ 'n', 'v' }, '<leader>kF', M.improve_flashcards, { desc = 'Diamond: improve flashcards', silent = true })
  vim.keymap.set({ 'n', 'v' }, '<leader>ki', M.improve,  { desc = 'Diamond: improve note',               silent = true })
  vim.keymap.set({ 'n', 'v' }, '<leader>km', M.markdown, { desc = 'Diamond: format markdown', silent = true })
  vim.keymap.set('n',          '<leader>kp', M.practice, { desc = 'Diamond: practice plan',   silent = true })
  vim.keymap.set({ 'n', 'v' }, '<leader>kx', M.example, { desc = 'Diamond: example',          silent = true })
  vim.keymap.set('n',          '<leader>kt', M.tree,            { desc = 'Diamond: knowledge tree',  silent = true })
  vim.keymap.set({ 'n', 'v' }, '<leader>kk', M.capture_context, { desc = 'Diamond: capture context', silent = true })
  vim.keymap.set('n', '<leader>kn', M.new_note, { desc = 'Diamond: new concept note', silent = true })
  vim.keymap.set('n', '<leader>kr', M.raw, { desc = 'Diamond: raw inbox (today)', silent = true })
  vim.keymap.set('n', '<leader>kT', M.template, { desc = 'Diamond: insert PACER template', silent = true })
  vim.keymap.set('n', '<leader>ko', M.organize, { desc = 'Diamond: organise raw by PACER', silent = true })
end

return M
