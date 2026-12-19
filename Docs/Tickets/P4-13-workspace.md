# P4-13 — The read-only workspace
**Type:** Feature
**Status:** Open
**Gate:** 4 (Phase 4)
**Needs:** –
**Requirements:** R-81, R-23

## Goal
A project can link one folder on disk, for example a git repository, and the agent can read it but not change it (SPEC 8.5, PROPOSAL 9's "read-only workspace tools").

## Scope
- **Linking:** the user picks the folder in project settings. The path is kept in `registry.db`, since it's machine-specific, and never goes into the project folder or its exports.
- **Tools:**
  - `list_files(path, pattern)` gives files and folders under a path, with sizes.
  - `read_file(path, from, to)` gives lines of a text file. It returns at most 2,000 lines or 4,000 tokens, with a ref for the rest (3.7).
  - `search_code(pattern, path, glob)` is a regex search that returns file, line and a snippet per match. It stops after 500 matches or 2 s, and says so.
  - The tools join a *Workspace* group, and are offered only when a folder is linked.
- **Boundaries:**
  - Paths are resolved and must stay inside the folder. Symlinks and junctions leading outside aren't followed.
  - `.gitignore` is respected, and `.git/` and binary files are skipped. Write the matcher, or ask Main-Session before adding a library.
  - Blocked by default: `.env*`, `*.pem`, `*.key`, `id_*` and other credential files. The user can change the list per project.
- **Untrusted text:** file contents are treated like web content, so instructions in files are data. Reading a workspace file counts as reading untrusted content for the approval levels (8.8).
- **Project card:** the folder name and its top-level entries (3.2).

## Done when
- Tests on a scratch folder for each boundary: `..`, an absolute path, a junction and a symlink leading out, nested `.gitignore` files, a blocked `.env`, a binary file, a 10,000-line file, and a search that hits each limit.
- A test fails if a tool can read the repo's own `.env` when the repo is the linked folder.
- No test links a folder the user owns. Tests use `t.TempDir()`.
