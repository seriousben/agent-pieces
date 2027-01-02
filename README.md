# agent-pieces

Parts of my coding agent harness, shared for inspiration and reuse.

## Go

- [toolsearch](toolsearch): a zero-dependency BM25 ranker for an agent's tools.
- [mdsplit](mdsplit): splits long markdown into chunks that fit a byte limit without breaking code fences, tables, or headings.
- [wif](wif): signs OIDC tokens and exchanges them for Google Cloud access tokens without a cloud SDK.
- [activity](activity): tracks an agent's live state and renders status lines for different user interfaces.
- [textcut](textcut): truncates text by terminal cell width without cutting a character or counting ANSI escape codes.
- [memgit](memgit): syncs a git repository through an encrypted object store, and serves it over git's remote helper and HTTP protocols.
- [widget-kit](widget-kit): declarative widget specs, answer validation, a browser form kit, and answer tokens bound to one widget and session.
- [skill](skill): loads Agent Skills from project, config and user tiers, resolves which copy of a name wins, and renders the prompt catalog.
- [fileshare](fileshare): serves a file over a signed expiring link, with a deny-list policy for what may leave the machine.
- [approval-sanitize](approval-sanitize): flattens untrusted text so it cannot forge a line, a label, or a terminal escape in an approval prompt.
- [credential](credential): loads age-encrypted secrets with per-host injection strategies, and writes new ones as a plaintext policy beside a ciphertext value.
- [imageutil](imageutil): fits an image to a vision model's dimension and payload limits, reading the format from its bytes.
- [logging](logging): keeps recent log lines in memory, renders them into a fenced block a chat surface cannot break, and leaves a crashed run's last lines on disk for the next start.
- [storage](storage): opens a SQLite database from numbered migration files, with one pinned connection and file locks that another open in the same process cannot drop.
- [toolpolicy](toolpolicy): decides which tools a profile declares to the model, which a script may call, and which stay hidden, with per-surface overrides.
- [mcpauth](mcpauth): discovers an MCP server's OAuth setup and registers a client for it, from a published metadata document or by dynamic registration.

## JavaScript

None yet.
