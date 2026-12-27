---
name: set-priority
description: Set the priority of this session. Use when the user asks to set or change the priority of this session.
argument-hint: minor|major|critical|blocker
allowed-tools: Bash(/usr/local/bin/mm session priority *)
---

Set the priority of this session to "$ARGUMENTS".

If the priority is empty, ask the user for it. It is one of "minor", "major", "critical" and "blocker". Do nothing else.

Otherwise run this command with the Bash tool:

```
/usr/local/bin/mm session priority $ARGUMENTS
```

Tell the user what the command printed. If the command fails, show its error message. Do not try another value.
