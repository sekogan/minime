---
name: link-ticket
description: Tie this session to a Jira ticket. minime then shows the session under the ticket. Use when the user asks to tie, attach or link this session to a ticket.
argument-hint: TICKET
allowed-tools: Bash(/usr/local/bin/mm session tie *)
---

Tie this session to the Jira ticket "$ARGUMENTS".

If the ticket ID is empty, ask the user for it. Do nothing else.

Otherwise run this command with the Bash tool:

```
/usr/local/bin/mm session tie $ARGUMENTS
```

Tell the user the result in one line. If the command fails, show its error message. Do not try another ID.
