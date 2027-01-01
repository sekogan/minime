# minime

minime is a tool for building a personal software factory.

Its goals are:

- to track agents and help manage them
- to enable agents to automatically run workflows in response to external events
- to minimize distractions
- to reduce mental load

minime runs and tracks many agent sessions for one user. Its command is "mm".
Each session runs in its own tmux window. You choose the command that starts
Claude Code there. It can start a container for each session.
A session can be linked to a ticket of any tracker.

## Requirements

- Go, to build "mm"
- tmux and fzf 0.74.0 or later on the host
- Claude Code, on the host or in a container image
- optional: a program that starts containers, such as Docker

## Install

1. Build and install "mm":

   ```
   make install
   ```

   The binary goes to "~/.local/bin/mm". Set "PREFIX" for another
   place, as in "make install PREFIX=/usr/local". The command prints
   the next steps.

2. Create the config file:

   ```
   mm config init
   ```

   The command writes an example to "minime/config.yaml" in the user
   config directory. That is "$XDG_CONFIG_HOME/minime/config.yaml". If
   "XDG_CONFIG_HOME" is unset, the file is
   "~/.config/minime/config.yaml". The command prints the path. It
   leaves an existing file as it is.

   Then choose the command that starts Claude Code. The file holds two
   samples for the key "start-command". The section "The start command"
   explains it. The comments in the file explain each key.

   | Key | Value |
   |---|---|
   | "start-command" | required. The command that starts Claude Code |
   | "tmux.server" | optional. The name of the tmux server for "tmux -L". Without it the name is "minime". "default" is the server of a plain "tmux" |
   | "project-masks" | optional. The masks that take the project out of a directory name |
   | "new-session-commands" | optional. The commands that start a new session with a first message. The session list and the list of each ticket show them. "title" is the text of the row. "directory" is optional and sets the directory of the session. "show-in" limits a command to one of the two |
   | "allowed-directories" | optional. The directories in which an agent can add a pending session. Their subdirectories are allowed too. Without it no agent can add one |
   | "background-watcher" | optional. "false" turns the background watcher off. Without the key it is on |
   | "automatic-starts.max-running-sessions" | required. No session starts by itself while this many sessions run. A session counts until the program in its window ends, also if the list shows it as stopped. The limit never blocks a start by you |
   | "automatic-starts.max-pending-sessions" | optional. minime drops a request of an agent while this many sessions are pending. One session can fill at most half of the places. The limit also applies while the background watcher is off. Without the key it is 50 |
   | "automatic-starts.burst" | optional. The most sessions that start by themselves in quick succession. Without the key it is 20 |
   | "automatic-starts.per-hour" | optional. The number of automatic starts that you get back each hour, up to the burst. Without the key it is 2. A start by you does not count |
   | "retention.sessions" | optional. The age after which minime deletes a stopped session. Examples are "90d" and "2y". Without the key it is "30d" |
   | "retention.tickets" | optional. The age after which minime deletes a ticket without sessions. Without the key it is "1y" |

   Each "mm" reads the file when it needs it. A change takes effect
   without a restart of tmux. A missing file is an error. So are a
   missing required key and an unknown key.

   End all sessions before you change "tmux.server". "mm" looks for them
   only on the new server. It would mark them as stopped while they still
   run.

   minime keeps its data in "$XDG_DATA_HOME/minime". If "XDG_DATA_HOME"
   is unset, the data goes to "~/.local/share/minime". The sessions and
   the tickets are in the SQLite database "model.db" there. This
   directory must be on a local disk. A network file system does not
   work. "mm" does not detect it.

   The files "model.db-wal" and "model.db-shm" can exist beside the
   database. They are a part of it. Never delete or copy one of the
   files alone.

3. Optional. Add these lines to "~/.tmux.conf". Use the path that "make
   install" printed if you set "PREFIX".

   ```
   run-shell "$HOME/.local/bin/mm tmux setup"
   set -g status-left-length 40
   ```

   The first line sets up the keys, the status line and the background
   watcher when the tmux server starts. Without it the picker does this once
   for each tmux server. It does so again after each edit of the config file
   and after each installation of "mm".

   The first line also repairs the settings of "mm" after a reload of
   "~/.tmux.conf". Without it a reload can remove the counter, a key or a hook.
   The picker does not notice this. Run "mm tmux setup" by
   hand then.

   Every tmux server reads this file. "mm tmux setup" does nothing in a
   server other than the one in the config file.

   The second line makes room for longer session names. By default the
   tmux status bar cuts a session name after 9 characters. A name such as
   "mm-PROJ-1234" is longer.

   "mm tmux setup" puts a counter in front of "status-right". Keep the
   line after any line that sets "status-right".

4. Open the picker in a terminal outside tmux:

   ```
   mm
   ```

   The start of the first session creates the tmux server.

## The start command

The key "start-command" in the config file holds the command that starts Claude
Code. "mm" runs it in a new tmux window, in the directory of the session. The
shortest one runs Claude Code without a container:

```
start-command: claude {{.AgentArgs}}
```

Warning: without a container an agent can change everything that you can change.
This includes your files and the database of minime. Any limit then comes only
from the permissions of Claude Code.

This sample runs each session in a Docker container. Replace the
image. The new one needs Claude Code.

```
start-command: |
  docker run --rm -it --workdir {{.WorkDir}} --volume {{.WorkDir}}:{{.WorkDir}}
    --volume {{.Home}}/.claude:{{.Home}}/.claude
    --env CLAUDE_CONFIG_DIR={{.Home}}/.claude
  {{- range .Mounts}}
    --volume {{.Path}}:{{.Path}}:{{if .IsReadOnly}}ro{{else}}rw{{end}}
  {{- end}}
  {{- range .Env}}
    --env {{.Name}}={{.Value}}
  {{- end}}
    my-claude-image claude {{.AgentArgs}}
```

- The user in the container must be able to read and write your files. This
  includes the mounted directories.
- "CLAUDE_CONFIG_DIR" keeps the settings of Claude Code in the mounted
  directory. Without it they are lost at the end of each container.
- The container does not use the file "~/.claude.json" of the host. So Claude
  Code can ask for its first setup again.
- Claude Code asks once whether you trust a directory. A session that starts by
  itself waits at this question. So first start a session in each such directory
  yourself.

This sample uses [curb](https://github.com/sekogan/curb), a tool that runs
Claude Code in a container.

```
start-command: |
  curb claude
  {{- range .Mounts}}
    --mount {{.Path}}:{{.Path}}:{{if .IsReadOnly}}ro{{else}}rw{{end}}
  {{- end}}
  {{- range .Env}}
    --env {{.Name}}={{.Value}}
  {{- end}}
    -- {{.AgentArgs}}
```

The value is a template of the Go package "text/template". It has these values:

| Value | Content |
|---|---|
| ".AgentArgs" | all arguments for Claude Code. "{{.AgentArgs}}" gives one argument for each. The last one can be the first message of the session. So put your own flags for Claude Code before it |
| ".WorkDir" | the directory of the session |
| ".Home" | your home directory on the host |
| ".Mounts" | a list of the paths that Claude Code and "mm" need. Each has a ".Path" and an ".IsReadOnly" |
| ".Env" | a list of the variables that Claude Code and "mm" need. Each has a ".Name" and a ".Value" |

Pass all of ".Mounts" and ".Env" to a container:

- Use the same path in the container as on the host.
- minime sets the variables only for the command itself. A container does not
  take them over by itself.
- Without them minime does not see what the session does. The hooks and the
  skills of minime then show an error in the session.
- If a container does not get ".Env", minime takes the start of a pending session
  for a failed one. It starts the session again later.
- The container needs the same operating system and CPU architecture as the
  host. The hooks and the skills run "mm" there.

"mm" turns off the background agents of Claude Code itself, through ".Env".

The window of the session shows the exact command. You can copy it into bash to
run it by hand in the directory of the session.

No shell runs the command. The reason is the first message of a session. An
agent can write it, and a shell could run a part of it.

- Spaces, quotes and "\" work as in a shell. A value never splits.
- "$HOME", "~", "*" and "|" are plain text.
- Put no quotes around "{{.AgentArgs}}". It would become one argument.
- To set a variable, write "env NAME=value claude {{.AgentArgs}}".

You can start a shell yourself. The script gets the arguments as "$@":

```
start-command: sh -c 'umask 077 && exec claude "$@"' sh {{.AgentArgs}}
```

Never put a template value into the script itself. The shell would run a
"$(...)" in the value.

## Use

- "mm" in a terminal outside tmux opens the picker. The chosen session
  then opens in the same terminal.
- In the tmux server of "mm" the prefix key and then "j" open the picker
  too. The prefix key and then "e" open the list of errors.
- "tmux -L minime attach" also brings you to the sessions. Use your name in
  place of "minime" if you set "tmux.server".
- Inside another tmux server "mm" stops with an error. Run it in a terminal
  outside tmux.
- "mm" finds its tmux server through "TMUX_TMPDIR". Use the same value in
  every terminal, or set it in none.
- The first list of the picker shows the sessions. Tab switches it to the
  tickets and back.
- "create a new session for a ticket" in the session list asks for the ticket
  and then for the directory. If minime holds the ticket, the session is linked
  from the start and gets no prompt. This is the same as "create a new
  session..." in the list of the ticket. For another ticket the session first
  runs "/mm:link-ticket". This brings the data of the ticket into minime and
  links the session.
- The key "new-session-commands" in the config file adds your own commands to
  the lists. In the session list a command with "{ticket}" asks for the ticket
  and then for the directory. Choose a ticket or type one. The session is
  linked if minime holds the ticket. Otherwise it starts without a link. The
  prompt can then ask the agent to run "/mm:link-ticket".
- A command with a "directory" in the config file does not ask for the
  directory. Without a question for a ticket Enter starts the session at once.
  The preview shows the directory. A typed ticket that minime does not hold
  then starts a session without the warning "Unknown ticket.".
- Type to filter the rows of a list. Type "^^" to see its commands.
- Enter takes the chosen row. If no row matches the typed text, a list stays
  open and says so. The menus "ticket?" and "directory?" then take the typed
  text. Alt-Enter takes exactly the typed text there, even if a longer row
  matches it. An example is "PROJ-12" next to "PROJ-123".
- Esc goes back to the previous menu. That menu keeps its text and its
  cursor. In the first list Esc closes the picker. Ctrl-C closes it from any
  menu.
- If a choice fails, the same menu shows the error. The typed text stays. If a
  start, a resume or the show of a session fails, "mm" ends with the error.
- A pending session waits for its first start. The pending sessions stand
  between the live and the stopped ones. The top one starts next unless you
  parked a pending one. Enter starts the chosen one at once.
- A pending session waits again if its program fails before Claude Code starts.
  It then stands behind the other pending ones. Its old window stays open and
  shows the error. The next start uses the same window.
- A pending session also waits again if you close its window before Claude Code
  starts. Remove the session with Ctrl-X if you do not want it.
- Ctrl-X removes a pending or a stopped session. It does nothing on a live
  session. The session leaves the lists, but its transcript stays. A removed
  pending session does not start by itself. A removal ends a park.
- Ctrl-X on a ticket removes the ticket and all its sessions. If one of them
  is live, nothing changes and the list says so.
- Ctrl-X on a removed session or ticket restores it. Enter on a removed session
  restores it too and starts or resumes it. A restored pending session can
  start by itself again.
- The restore of a ticket restores all its sessions. The restore of one session
  also restores its ticket, but no other session. A session that is new in a
  removed ticket restores the ticket too. A sync by an agent does not.
- "show removed sessions" adds the removed sessions to the session list and to
  the lists of the tickets. "show removed tickets" in the list of all tickets
  does the same for tickets. The rows show "removed" in place of the state or
  the kind. The command then reads "hide removed sessions" or "hide removed
  tickets". The setting ends when the picker closes. After both commands the
  cursor is on the first row.
- The menu "ticket?" never shows a removed ticket. You can still type its ID.
- Enter on a removed ticket opens its list. This list always shows the removed
  sessions.
- A removed session stays until minime deletes it as an old one. See "Old
  sessions and tickets".
- Alt-N does the same as Enter on "create a new session...". It works on every
  row of the session list and of the list of a ticket. It ignores the typed
  text.
- Alt-T does the same as Enter on "create a new session for a ticket...". It
  works on every row of the session list. It ignores the typed text and the
  ticket of the row.
- Alt-P parks a session in any state. Use it to postpone a session. A second
  Alt-P ends the park. Only a removal ends it too. You can enter a parked
  session, type prompts, end it and resume it. After "/clear" or "/branch" the
  new session is not parked. Alt-P works in the sessions view and in the list of
  a ticket. The cursor stays on the session.
- The parked sessions stand between the working and the pending ones. The one
  with the latest activity comes first. The row shows "parked" in place of the
  state. The icon still shows the state, and the unread mark stays. A parked
  session that asks something stays there too.
- A parked pending session still starts by itself in its turn. A running
  parked session counts for the limit of running sessions.
- The tmux status line counts the asking sessions and the ready
  sessions that you have not seen yet. It leaves out the parked
  sessions and the session that the terminal shows.
- Inside a session, "/mm:link-ticket PROJ-1234" links the session
  to the ticket.
- Inside a session, "/mm:unlink-ticket" unlinks the session
  from its ticket.
- Inside a session, "/mm:set-priority major" sets the priority of the session.
  The priority of a linked ticket wins over it.
- After "/clear" the new session has no ticket and no priority of its own. After
  "/branch" it has both from the old session. The directory stays the same in
  both cases.
- Inside a session, "/mm:sync-ticket PROJ-1234" gives minime the current data
  of the ticket. The agent fetches it with its own tools. So this works for
  any tracker that the agent can read. minime adds the ticket or updates it
  at its next refresh. It never replaces newer data with older data. The
  skill does not link the session.
- Inside a session, "/mm:goto-session PROJ-1234" takes you to another
  session. This is the session of the ticket with the latest activity. minime
  resumes it if it is stopped. A description such as "the PR with the new
  questions" works too. The agent then finds the ticket. The session that you
  are in, the pending ones and the removed ones do not count.
- minime drops such a request after 5 seconds or if no terminal shows the
  session. If the picker or the list of errors reads it first, minime does not
  go to the other session. Close it and ask again. Without the background
  watcher only these two and the tmux status line read the request.
- Inside a session, "/mm:add-session DESCRIPTION" adds a pending session. The
  section "Sessions from agents" explains it.

## Sessions from agents

An agent can add pending sessions with the skill "/mm:add-session". An example
is a session that reads your messages in a loop and hands each task to a new
session. The description must hold the directory and the first message of the
new session. It can hold a ticket ID. Example:

```
/mm:add-session In /home/user/src/app fix the ticket PROJ-1234.
```

First list the directories that agents can use in the config file:

```
allowed-directories:
  - ~/src
```

Without this key minime drops every request. A directory below a listed one is
allowed too. minime follows all symbolic links before it checks the list.

- minime applies the request at its next refresh. The background watcher
  refreshes soon after the request. It then starts the session within the
  limits of "automatic-starts". You can also start it in the picker.
- With "background-watcher: false" the next "mm" command applies the request.
  Only you can then start the session.
- minime drops a request if its directory is not allowed or does not exist. It
  also drops one with a ticket that it does not hold.
- minime also drops a request while 50 sessions are pending or while 25
  pending ones come from the same session. Removed ones do not count. The key
  "automatic-starts.max-pending-sessions" changes the number. This limit also
  applies while the background watcher is off. minime does not try a dropped
  request again. So ask for at most 25 sessions at once.
- A request can have a key. The key names the work, such as "PROJ-1234 fix
  app". minime adds one session per key, whichever agent sends it. So a loop
  that sees the same message twice adds no second session. A request without a
  key never counts as a repeated one.
- The agent chooses the key, or you name one in the description. The same work
  must always give the same key. So a key holds no date, no time and no random
  value.
- minime knows a key only while it holds the session. This includes a removed
  session. So a repeated request does not bring it back. After minime deletes
  the session as an old one, the same key adds a session again.
- The first message can have at most 8192 bytes.
- The preview of a pending or stopped session shows which session added it and
  when.
- If the directory or the first message is missing, the agent asks you. An
  unattended loop can then stop until you answer. So tell the agent in its
  instructions what to do with a message that names no directory.

An unattended agent must not stop at a permission dialog. So allow the two
skills in the settings of the Claude Code that runs the sessions:

```
{
  "permissions": {
    "allow": ["Skill(mm:add-session)", "Skill(mm:sync-ticket)"]
  }
}
```

The agent also needs the permission for the tools that read your tracker.

Warning: minime does not ask you before it starts such a session. An agent
writes the first message, and that agent may have read text from untrusted
sources. So list only directories where this is safe.

## Background watcher

The background watcher is one "mm" process. The setup of the tmux server
starts it. The picker runs this setup if the server does not have it yet.
"mm tmux setup" always runs it. The process ends with the tmux server, so
there is nothing to install. It works on Linux only.

It works after each event of a session and does this:

1. It refreshes the sessions.
2. It starts the pending sessions within the limits of "automatic-starts".
   If "burst" and "per-hour" allow no more, the top of the session list
   shows when the next one can start.
   Tickets with a higher priority come first, then older tickets.
3. It deletes old sessions and tickets. See "Old sessions and tickets".

It also does this at its start and every 5 minutes.

A start can fail before Claude Code runs. An example is a missing container
image. The session then stays pending. It does not start by
itself again in the next hour.

Three failed starts in a row pause the automatic starts. If the same session
fails several times in a row, this counts once. The top of the session list
shows during the pause when the next try is. The background watcher tries one
session each hour. The pause ends when Claude Code starts in any session.

To end the pause earlier:

1. Look at the error in the window of a failed session.
2. Repair the fault.
3. Press Enter on a pending session in the picker. The pause does not block
   you.

The process gets its environment from the tmux server. A session that
starts by itself needs the "PATH" there to find the program of
"start-command". Without the program the session stays pending and
"watcher.log" names the cause.
"SSH_AUTH_SOCK" is the path of the socket of your SSH agent. Such a
session gets the value from the start of the process. Some systems change
this path at each login. Restart the tmux server then.

After a crash nothing starts the process again by itself. The picker does
not check for a crash. Run "mm tmux setup" to start it.

Errors go to the file "watcher.log" in the data directory.

To pause the background watcher, set "background-watcher: false" in the
config file. The process ends at once. Set "true" and open the picker to
start it again. The example config lists the effects.

### Old sessions and tickets

The background watcher deletes sessions and tickets that were not used for a
long time. It deletes them only from minime. The transcripts of Claude Code and
the tickets in the tracker stay.

Two keys of the config file set the age for the deletion:

- "retention.sessions" is for stopped sessions. It is also for the pending
  sessions that you removed with Ctrl-X. Without the key it is 30 days. A parked
  session is never deleted.
- "retention.tickets" is for tickets without sessions. Without the key it is one
  year. A ticket with a session is never deleted, also if you removed both.

The periods are the same for removed sessions and tickets.

The column "AGE" of the picker shows this age. The age of a ticket without
sessions counts from the last activity of the sessions that it had. If it never
had one, the age counts from the time when minime added the ticket. A sync does
not change the age.

minime does not delete an old session or ticket at once. It waits 24 more hours,
and the time while the computer is off counts too. If you resume or park the
session before the end, it stays. A ticket stays if it gets a session. After the
end of a park an old session gets the full 24 hours again.

A removal and a restore do not change when minime deletes a stopped session or a
ticket. But a removal ends a park. If the parked session is old and stopped,
minime deletes it about 24 hours later, even if you restore it with Ctrl-X. To
keep it, park or resume it after the restore.

minime deletes an old pending session about 24 hours after you remove it. If you
restore it in this time, it stays.

A deletion is final, and nothing warns you before it. The recent directories in
the picker come from the sessions that minime holds. Removed sessions do not
count. So a directory leaves that list when you remove its last session or when
minime deletes it.

To keep everything, use a long period such as "100y". Nothing is deleted while
the background watcher is off.

### Remove an old timer

Version 0.15.0 and older did this work from a systemd user timer. If
you installed it, "mm watcher uninstall" of the old version removes it.
The new version does not have this command. The old timer then fails
every 5 minutes. Remove it by hand:

```
systemctl --user stop minime-watcher.timer minime-watcher.service
systemctl --user disable minime-watcher.timer minime-watcher.service
rm ~/.config/systemd/user/minime-watcher.timer
rm ~/.config/systemd/user/minime-watcher.service
systemctl --user daemon-reload
```

If "XDG_CONFIG_HOME" is set, the two files are in "systemd/user" there.

## Update

Leave out steps 1 and 2 if you checked out a tag.

1. Run "git pull".
2. Read this section again in the new README. It can name versions that
   you must not skip. Then go on with step 3 there.
3. Run "mm --version". If it prints a version before 0.22.0, follow
   "Update from a much older version" below first. That section also
   helps if you already installed a version that is too new.
4. Set "background-watcher: false" in the config file. Otherwise a pending
   session starts when you end another one.
5. End all sessions. A running session keeps the older plugin. In a container
   it also keeps the older "mm". You can resume all sessions after the update.
6. Run the installed "mm" once in a terminal outside tmux. It reads the last
   events of the ended sessions. Then close every open picker.
7. Run "make install".
8. Did the old version print 0.22.0? Then run "mm store upgrade". Run it too if
   "mm" reports the wrong schema version 10 or 11. End all sessions and close
   every picker first, as in steps 5 and 6. The command keeps the old database
   in the data directory. The name of the copy has the old schema version, as in
   "model-v10.db". A second upgrade from the same version replaces this copy.
   Move it to another place to keep it. The new version deletes stopped
   sessions that are older than 30 days. It waits 24 hours before the first
   deletion. To keep them longer, add the key "retention.sessions" to the config
   file now. See "Old sessions and tickets".
9. Set "background-watcher: true" and open the picker. Leave out this step to
   keep the background watcher off.

To go back to the older version:

1. Repeat steps 4 to 6.
2. Run "tmux -L minime kill-server". Use your name in place of "minime" if
   you set "tmux.server". With the name "default" this also ends your other
   tmux sessions. Without this step the status line of tmux can make a new
   empty database.
3. Move "model.db" away together with its "-wal" and "-shm" files. Then
   rename the copy, such as "model-v10.db", to "model.db".
4. Remove the key "retention" from the config file. The older version does not
   know it.
5. Install the older version.
6. Repeat step 9 to turn the background watcher on again.

The changes since the upgrade are lost.

### Update from a much older version

Some versions change the settings or the data. Later versions no longer
help with such a change. So do not skip the versions of this list:

- v0.8.1: the settings move from environment variables into the config
  file.
- v0.9.1: the sessions and the tickets move from JSON files into the
  database.
- v0.10.2: the database gets schema version 2.
- v0.11.0: the database gets schema version 3.
- v0.14.0: the database gets schema version 4. The key
  "ticket-session-prompts" of the config file becomes
  "new-session-commands".
- v0.15.0: the database gets schema version 5.
- v0.16.0: the database gets schema version 6. The sections "jira" and
  "watchers" of the config file go away. The key "max-live-sessions" is
  required at the top level.
- v0.17.0: the database gets schema version 7. The key "max-live-sessions"
  of the config file becomes "max-running-sessions" in the section
  "automatic-starts".
- v0.18.0: the database gets schema version 8.
- v0.19.0: the database gets schema version 9.
- v0.22.0: the database gets schema version 10. The key "name" in
  "new-session-commands" of the config file becomes "title". The key
  "start-command" is required.

Install each version of the list that is newer than yours, in the order of
the list:

1. Run "git fetch --tags" and then "git checkout v0.22.0" with the tag
   of the version.
2. Follow the section "Update" of the README there. Leave out its steps 1
   and 2.

Then run "git switch master" and update as described above.

Did you already install a version that is too new? "mm --version" does not
help then, because it prints the new version. Find the right version of the
list this way:

1. Copy the config file. You need the copy in step 4.
2. Change the config file for the new version:
   - If the file has the key "ticket-session-prompts", rename it to
     "new-session-commands".
   - Rename the key "name" to "title" in each entry of "new-session-commands".
   - Set "background-watcher: false".
   - Add the key "start-command" if it is missing. See "The start command".
   - Add the section "automatic-starts" with the key "max-running-sessions" if
     it is missing. If the file has the key "max-live-sessions", take the
     value from there. The key is at the top level or in the section
     "watchers". Otherwise "5" is a good start.
   - Remove the key "max-live-sessions" at the top level.
   - Remove the sections "jira" and "watchers". Keep the file with the Jira
     API token. The versions before v0.16.0 need it.
3. Run "mm" in a terminal outside tmux. Look for the signs below. Without a
   sign go on with step 9 of "Update".
4. Keep the changed file if you go on with v0.17.0 or a later version of the
   list. The versions before v0.22.0 do not know "title" and "directory" in
   "new-session-commands". Rename "title" back to "name" and remove
   "directory". They do not know "start-command" either, so remove it. Before
   you install an older version of the list, put the copy back. Rename or
   remove the keys that this version does not know. An unknown key is an error.

| Key | Versions of the list that know it |
|---|---|
| "jira" | before v0.16.0. It is required with "url", "user" and "token-path" |
| "watchers" | v0.11.0 to v0.15.0 |
| "tmux" | v0.14.0 and later |
| "ticket-session-prompts" | before v0.14.0 |
| "new-session-commands" and its "show-in" | v0.14.0 and later |
| "name" in "new-session-commands" | v0.14.0 to v0.19.0 |
| "title" and "directory" in "new-session-commands" | v0.22.0 and later |
| "start-command" | v0.22.0 and later. It is required |
| "allowed-directories" | v0.15.0 and later |
| "background-watcher" | v0.16.0 and later |
| "max-live-sessions" at the top level | v0.16.0. It is required |
| "automatic-starts" | v0.17.0 and later. Its key "max-running-sessions" is required |
| "retention" | none. Only versions after v0.22.0 know it |

The signs are:

- "mm" reports the wrong schema version 1. Go on with v0.10.2 of the
  list.
- "mm" reports the wrong schema version 2. Go on with v0.11.0 of the
  list.
- "mm" reports the wrong schema version 3. Go on with v0.14.0 of the
  list.
- "mm" reports the wrong schema version 4. Go on with v0.15.0 of the
  list.
- "mm" reports the wrong schema version 5. Go on with v0.16.0 of the
  list.
- "mm" reports the wrong schema version 6. Go on with v0.17.0 of the
  list.
- "mm" reports the wrong schema version 7. Go on with v0.18.0 of the
  list.
- "mm" reports the wrong schema version 8. Go on with v0.19.0 of the
  list.
- "mm" reports the wrong schema version 9. Go on with v0.22.0 of the
  list.
- "mm" reports the wrong schema version 10 or 11. Go on with step 8 of
  "Update".
- The picker is empty, and the data directory holds "tickets/*.json" or
  "sessions/*.json". "mm" did not look for these files and made an empty
  database. Move it away with the steps below. Then go on with v0.9.1 of
  the list.

1. Remove the systemd timer as described in "Remove an old timer". Close
   every open picker and end all sessions.
2. Run "tmux kill-server" and "tmux -L minime kill-server". Use your name
   in place of "minime" if you set "tmux.server". Otherwise the status
   line of tmux makes a new empty database.
3. Move the files of the database away together:

   ```
   D="${XDG_DATA_HOME:-$HOME/.local/share}/minime"
   B="${D:?}/sqlite-backup-$(date +%Y%m%d-%H%M%S)"
   mkdir "$B" && mv "${D:?}"/model.db* "$B/"
   ```

## Uninstall

1. Set "background-watcher: false" in the config file. Otherwise a pending
   session starts when you end another one. Then end all sessions.
2. Run "make uninstall" with the same "PREFIX". It removes the binary.
3. Remove the lines from "~/.tmux.conf" by hand.
4. Remove the systemd timer if an old version installed it. See "Remove an old
   timer".

The data directory stays.

## License

minime is under the MIT license. The file "LICENSE" holds its text.
