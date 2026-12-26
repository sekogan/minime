---
name: add-session
description: Ask minime to add a pending session. Use when the user or your instructions ask to add or queue a session, or to hand work to a new session. The arguments must hold the directory and the prompt of the new session. They can hold a ticket ID.
argument-hint: DESCRIPTION
allowed-tools: Skill(mm:sync-ticket), Bash(/usr/local/bin/mm session add *)
---

Ask minime to add a pending session for this description: "$ARGUMENTS".

Find these values in the description:

| Flag | Value |
|---|---|
| `--directory` | Required. The directory in which the new session starts. It is an absolute path on the host. |
| `--prompt-file` | Required. Always `-`. The command then reads the prompt from its input. The prompt is the first message of the new session. |
| `--ticket` | Optional. The ID of the ticket that the new session belongs to. |
| `--key` | Optional. The name of the work. The rules for the key say when to give it. |

If the directory or the prompt is missing, ask the user for it. Do nothing else. Do not guess a directory.

Rules for the prompt:

- Use the text of the description. Do not add work that it does not ask for.
- The new session does not know this conversation. If the text refers to it, write the facts into the prompt.
- The prompt can have at most 8192 bytes.

Rules for the key:

- The key is optional. It protects against duplicates when the same request can come again. An example is an agent that watches messages in a loop. For a one-time request leave the key out.
- A key names the work. minime adds one session per key, whichever agent sends it. A repeated request with the same key adds nothing.
- If the user or your instructions name a key, use it unchanged.
- Otherwise build it from the cause, the purpose and the last part of the directory. For `/home/user/src/app` an example is `PROJ-1234 fix app`.
- The same work must always give the same key. So never put a date, a time or a random value in it.
- The key is one line of at most 200 bytes.

If there is a ticket ID, first run the skill "/mm:sync-ticket" with it. If its command did not run or failed, do not add the session. Tell the user why. Otherwise use exactly the ticket ID of the sync command.

Rules for the command:

- Put each value in single quotes.
- Write a single quote inside a value as `'\''`.
- Write the prompt between the first line of the command and the line `MM_PROMPT_END`. Copy it as it is. Quote and escape nothing in it.
- If the prompt itself holds the line `MM_PROMPT_END`, use another word in both places.
- Leave out `--key` and `--ticket` if you have no value for them.
- Run only this one command. Join nothing to it.

Run the command with the Bash tool. This example is for a ticket and a prompt with three lines:

```
/usr/local/bin/mm session add --key 'PROJ-1234 fix app' --directory '/home/user/src/app' --ticket 'PROJ-1234' --prompt-file - <<'MM_PROMPT_END'
Fix the ticket PROJ-1234.

Don't push the branch.
MM_PROMPT_END
```

Tell the user what the command printed. Say nothing else about the new session. If the command fails, show its error message. Do not try another directory.
