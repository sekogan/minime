---
name: link-ticket
description: Link this session to a Jira ticket. minime then shows the session under the ticket. Use when the user asks to link, attach or tie this session to a ticket.
argument-hint: TICKET
allowed-tools: Bash(/usr/local/bin/mm session link-ticket *)
---

Link this session to the Jira ticket "$ARGUMENTS".

If the ticket ID is empty, ask the user for it. Do nothing else.

Otherwise run this command with the Bash tool:

```
/usr/local/bin/mm session link-ticket $ARGUMENTS
```

Tell the user the result in one line. If the command fails, show its error message. Do not try another ID.
