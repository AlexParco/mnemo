**Pending is the project's living state**, what a later session resumes from. `mnemo_write_pending` replaces the
whole file, so load the project first and send the merged result, with the `pending_version` it came with as
`base`. If it is refused because the list changed, load again and merge; never resend without `base` to get past it.

Sections are free-form, and the card lists the unchecked items of every one of them: `## In progress` and `## Next`
first, then anything else you add (`## Blocked`, `## Debt`, `## Branches`, `## Risks`), labelled with its section.
Ticking an item off takes it off the card. Add only the ones this project needs; do not copy another project's or
force empty ones.

**Finish an item by ticking it, never by removing it.** Write `- [x]`; you may also move it under `## Done`, but the
tick is what counts. The card lists unchecked items from every section, `## Done` included, so an item moved there
without being ticked stays on the card labelled done, which is the one thing the card must never show. Ticking takes
it off, the person still sees only what is left, and the next session can tell "already done" from "never started".
Deleting it destroys that difference.

**Do not prune `## Done`.** A ticked item costs one line and the card never shows it, so there is no reason to
delete the record of what was finished — that record is the only thing standing between a completed task and the
next session proposing it again. When you load a project you get the recent ones and a count of the rest; ask for
more if you need to know whether something older was done.

**Graduate the lesson, keep the entry.** When a finished item left a rule, a constraint or a trap that will matter
later, write that as a memory, where search finds it. That is in addition to the ticked entry, never instead of it:
the memory holds what was learnt, the pending list holds that it happened.
