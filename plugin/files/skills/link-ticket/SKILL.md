---
name: link-ticket
description: Link this session to a ticket. minime then shows the session under the ticket. Use when the user asks to link, attach or tie this session to a ticket.
argument-hint: TICKET-ID
allowed-tools: Skill(mm:sync-ticket), Bash(/usr/local/bin/mm session link-ticket *)
---

Link this session to the ticket "$ARGUMENTS".

If the ticket ID is empty, ask the user for it. Do nothing else.

Otherwise run the skill "/mm:sync-ticket" with "$ARGUMENTS". If its command did not run or failed, do not link the session. Tell the user why.

Then run this command with the Bash tool. Replace `PROJ-1234` with exactly the ticket ID of the sync command, quoted the same way. Join nothing to the command.

```
/usr/local/bin/mm session link-ticket 'PROJ-1234'
```

Tell the user in one line that the link is recorded. If the command fails, show its error message. Do not try another ID.
