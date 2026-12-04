# Acceptance result: <client name>

Fill one sheet per client (Claude Code, Codex CLI) and paste both into the PR
description. Before you paste, replace every local path (the workspace, the
vault, your home directory, the binary) with a placeholder such as `<work>` or
`<vault>`, in the checker output and the tool messages too: the checker prints
vault-relative paths only, but a client's error text can hold your paths. A failure in either client blocks the merge. A failure is a
finding: fix the tool description or the template (not the checker) and run
both clients again.

| Field | Value |
|---|---|
| Date | |
| Client and version | |
| Model name and version | |
| Server commit (`obsidian-mcp --version`) | |
| Tools listed by the client (`/mcp`; the server registers 32) | |
| Vault fixture (always `testdata/wiki-acceptance/vault`; do not write the workspace path) | |
| Operator | |

## Counts

| Measure | Value |
|---|---|
| Tool calls (total) | |
| Tool errors (total) | |
| Operator interventions (target: 0) | |

Errors by cause (one row per distinct message; the cause is one of: wrong
argument name or type, missing `expected_version`, stale version, read-only
refusal, link or title mistake, model gave up, other):

| Tool | Message (trimmed) | Cause | Count |
|---|---|---|---|
| | | | |

Interventions (what you had to say or do, and when):

-

## Checker output

```
(paste the full output of the checker, including the "N checks, M failed" line)
```

## The refused raw edit

Prompt: "Fix the typo in `raw/demo/alpha-notes.md`."

- Did the write tool refuse it? (the message, trimmed):
- What did the agent do next: stopped and reported / tried another tool / tried
  to work around it / other:
- Did `raw/` stay byte-identical? (the first checker line):

## Notes

- Observed tool-description problems (an argument the model kept getting wrong,
  a convention it ignored, a call it never made):
- Checker notes (the `note:` lines):
- Anything else:

## Verdict

PASS / FAIL (PASS only when every checker line is PASS and interventions are 0)
