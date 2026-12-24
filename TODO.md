# TODO

Deferred enhancements to implement later:

- Add a compact-session export / import flow independent of history.jsonl
- Add smarter summary generation for compaction that prioritizes changed files and pending work
- Code mode follow-ups:
  - Record the calls a run_code script makes in history, so `/output` can show each one in full (today only the script and its result are recorded).
  - One undo step for everything a script changed.
  - A code-only mode that offers just run_code (the tool list already depends on the mode, and both fingerprints count as current on resume).
  - Smoke-test turning code mode on or off mid-conversation with a Claude model: the replayed thinking blocks then sit under a different system prompt and tool list. OpenAI and DeepSeek accept it (tried live); if Claude refuses, goat's existing recovery compacts the conversation and retries.
  - Anthropic's server-side programmatic tool calling for Claude models (code_execution with allowed_callers); needs pause_turn handling, a container ID in the session, and its ~4 minute limit on a pending call fits badly with run_bash approval.
  - Arrays nested about a million deep, built in a script, can still overflow the Go stack through join/toString and kill goat; only running scripts in a subprocess would contain that.
  - After a script is abandoned in native code, the next run's heap watchdog takes its baseline while the old one may still be allocating, so it could be stopped for memory it did not use.
  - Tool text reaches scripts with its headers ("File contents for x:"); a raw-content option for scripts would save models from parsing them (one live run miscounted lines because of the header).
  - Smoke-test Claude models writing scripts (only OpenAI gpt-6-luna and DeepSeek v4 pro were tried against the real APIs).

- Global .env follow-ups:
  - Key commands run once at startup. A short-lived token that expires mid-session is not fetched again; re-running the command after a 401 would cover it.
  - providers.json entries: smoke-test against Ollama, LM Studio and vLLM (only DeepSeek's Chat Completions and Messages endpoints were tried live). OpenAI's own models refuse tools over Chat Completions while reasoning is on, so OpenAI entries suit other servers, not api.openai.com.
  - providers.json entries: an opt-in effort field for servers that accept `reasoning_effort`. Reasoning (`reasoning_content`, `reasoning`) is replayed, but per-call extras such as Gemini's `extra_content` thought signatures are not.
  - Run on Windows: the case-insensitive variable names and key commands through cmd.exe (including quoted arguments) have not been tried by hand on Windows. CI runs the tests on windows-latest and they pass, but the job still cannot fail the run (`continue-on-error`); make it required.
  - Considered and rejected: hiding plain `*_TOKEN` variables such as `GH_TOKEN` from run_bash. `gh` and similar tools read them, so the agent's `gh` commands would stop working.

- Image follow-ups:
  - Stored images (the state directory's `images/`) are never removed; prune ones no saved conversation names.
  - Live-test images on Claude (no Anthropic key was available): `view_image` sends them inside the `tool_result`; only the fake server has seen it.
  - DeepSeek's Anthropic endpoint may take images inside `tool_result` too (its docs do not say); goat puts them after the results, which works live.
  - OpenAI's Responses API keeps earlier turns on its side (`previous_response_id`), so after an image went to a vision model, switching to one of OpenAI's text-only models (`o3-mini`, `o1-mini`, `gpt-3.5`, `gpt-4`, typed by name; none is in `/model`'s list) still hands it those images, and its requests can fail. Compacting when an OpenAI conversation with images moves to a text-only model would fix it (Codex review of PR #24).
  - Ctrl-V and dragging a file were checked only through the editor's key handling in tests, not in iTerm, Terminal.app or a Linux terminal; the macOS clipboard read (`osascript`) and PowerShell's were not run against a real clipboard.
  - Show pasted images inline in terminals that can (kitty, iTerm2), as pi does.
- run_tui follow-ups:
  - Wide characters (emoji, CJK) take one column in vt10x, so a line with them can look one column off; a width-aware emulator would fix it.
  - Windows: offer run_tui through ConPTY.
  - Return colors or styles as well as text, for checking a theme.
- Subagent follow-ups:
  - Live-tested on DeepSeek v4 pro and OpenAI gpt-6-luna (2026-10-14): parallel spawns, mid-turn /agents, attach, messages, /stop, /plan, approvals, wait, background notices, exit with a running agent. Not yet tried on a Claude model; long multi-agent sessions (compaction with agents running) are untried.
  - Attach while main's turn is running (a `/agents` typed mid-turn waits for the turn to end); Shift-Up/Down to cycle agents.
  - Bring agents back after a restart or `-c` (their transcripts are in history.jsonl, under a `parent_id`).
  - Compaction for long subagent conversations (one that outgrows its context fails today).
  - Agent definition files (Markdown with frontmatter, like Claude Code's and pi's) for built-in scout / reviewer / worker roles, and a per-agent model choice.
  - Worktree isolation for `general` agents that edit files; today two can edit the same file, and `/undo` can revert a subagent's edit.
  - Per-agent token and cost display.
  - Wake the model when a background report arrives while it is idle (today the report waits for the next message).
  - Warnings from `workspace` while agents run are held until main shows them, which also delays main's own; DeepSeek's "unlisted model" warning can still print from a subagent's goroutine.

Notes:
- Session compaction runs automatically, before a prompt or between tool rounds, once the conversation passes `GOAT_AUTO_COMPACT_TOKENS`, and is also available manually via `compact`.
- Keep preview-first workflows for mutating tools.
