# Working agreement

- To migrate a consumer repository, start with its URL and [the migration guide](docs/migrate.md).

- Before creating, editing or deleting files, show the proposed diff and wait for explicit approval.
- Apply only the approved changes. Agreement with an approach does not approve unseen code.
- If additional changes are needed, propose them separately before editing.
- Commit, push and change infrastructure only when explicitly requested.
- Prefer native Woodpecker plugins and configuration over custom scripts.
- Keep Updatecli as a companion tool. Use only official Updatecli releases,
  plugins and configuration; do not maintain a custom runner or update logic.
- Keep proposals, comments and documentation short: what, why, how to verify.
- Distinguish proposed, implemented and tested behavior.
- Implement CI functionality in RevoTale/ci.
- Propose extraction into RevoTale/woodpecker-toolkit only when it provides
  clear general-purpose value to users outside RevoTale.
- Do not extract code merely to share it between our repositories.

## Reviewing a CI change

- Name who relies on the behavior and where it is controlled: this repository,
  the consumer's workflow, or the Woodpecker server.
- For a decision with a real tradeoff, explain when the strongest alternative
  would work better. Use a concrete example.
- Follow the affected path from its trigger to the result a consumer sees.
  If the change affects publication, check what a retry does after a partial
  failure. For example, does the release tag still resolve to the tested digest?
- Report what you verified locally, what ran on the server, and what remains
  untested. After a correction, recheck the affected example and instructions.

# Decisions

- Read DECISIONS.md before proposing or making changes.
- Check relevant decisions against the current implementation and sources.
  Explain conflicts; do not silently override agreed decisions.
- After the user approves a key decision, update DECISIONS.md automatically.
  Recording it needs no separate approval; implementation still does.
- Record decisions that affect future work: architecture, dependencies,
  security, interfaces and working agreements.
- Use "We do / Why". Keep wording short and concrete.
  Include the important tradeoff or rejected alternative when relevant.
- Keep one entry per decision. Update changed decisions, merge duplicates
  and remove obsolete entries. Git preserves their history.
- Record agreement, not implementation or test status.
- Record the user's reason for a decision, not your inferred justification.
- If the reason is unclear or missing, ask before recording it.
- You may shorten the wording, but must preserve the user's meaning.
- For dependency-update integration, read docs/integrate-dependency-updates.md.
