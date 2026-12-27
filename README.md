# minime

minime is a tool for building a personal software factory.

Its goals are:

- to track agents and help manage them
- to enable agents to automatically run workflows in response to external events
- to minimize distractions
- to reduce mental load

minime runs and tracks many agent sessions for one user. Its command is "mm".
Each session runs in its own tmux window and in its own curb container.
A session can be linked to a ticket of any tracker.

## Requirements

- Go, to build "mm"
- tmux and fzf 0.74.0 or later on the host
- curb and Claude Code
- "CLAUDE_CODE_DISABLE_AGENT_VIEW=1" in the environment of each
  container. It turns off background agents. With them, "/fork" starts a
  session in the background. "mm" would take it for the session in the
  window and show the old one as stopped.

## Install

1. Build and install "mm":

   ```
   make install
   ```

   The binary goes to "~/.local/bin/mm". Set "PREFIX" for another
   place, as in "make install PREFIX=/usr/local". The command prints
   the next steps.

2. Create a Jira API token with scopes. The scope "read:jira-work" is
   enough. Put the token into a file that only you can read.

3. Find the cloud ID of your Jira site. The address
   "https://<site>.atlassian.net/_edge/tenant_info" returns it.

4. Create the config file:

   ```
   mm config init
   ```

   The command writes an example to "minime/config.yaml" in the user
   config directory. That is "$XDG_CONFIG_HOME/minime/config.yaml". If
   "XDG_CONFIG_HOME" is unset, the file is
   "~/.config/minime/config.yaml". The command prints the path. It
   leaves an existing file as it is.

   Fill in the "jira" keys with the values of steps 2 and 3. Remove the
   "#" in front of them. Until then "mm" fails with a missing
   "jira.url". The comments in the file explain each key.

   | Key | Value |
   |---|---|
   | "max-live-sessions" | required. No session starts by itself while this many run. It never blocks a start by you |
   | "jira.url" | required. "https://api.atlassian.com/ex/jira/<cloud ID>" |
   | "jira.user" | required. The email of your Atlassian account |
   | "jira.token-path" | required. The path of the token file. "~/" at the start stands for your home directory |
   | "tmux.server" | optional. The name of the tmux server for "tmux -L". Without it the name is "minime". "default" is the server of a plain "tmux" |
   | "background-watcher" | optional. "false" turns the background watcher off. Without the key it is on |
   | "project-masks" | optional. The masks that take the project out of a directory name |
   | "new-session-commands" | optional. The commands that start a new session with a first message. The session list and the list of each ticket show them. "show-in" limits a command to one of the two |
   | "allowed-directories" | optional. The directories in which an agent can add a pending session. Their subdirectories are allowed too. Without it no agent can add one |
   | "watchers.jira.rules" | optional. What to do with a Jira ticket that "mm" does not hold yet. It turns the Jira watcher on |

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

5. Optional. Add these lines to "~/.tmux.conf". Use the path that "make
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
   "~/.tmux.conf". Without it a reload can remove the counter, the key of the
   picker or a hook. The picker does not notice this. Run "mm tmux setup" by
   hand then.

   Every tmux server reads this file. "mm tmux setup" does nothing in a
   server other than the one in the config file.

   The second line makes room for longer session names. By default the
   tmux status bar cuts a session name after 9 characters. A name such as
   "mm-PROJ-1234" is longer.

   "mm tmux setup" puts a counter in front of "status-right". Keep the
   line after any line that sets "status-right".

6. Run "mm" in a terminal outside tmux. The start of the first session
   creates the tmux server.

## Use

- "mm" in a terminal outside tmux opens the picker. The chosen session
  then opens in the same terminal.
- In the tmux server of "mm" the prefix key and then "j" open the picker
  too.
- "tmux -L minime attach" also brings you to the sessions. Use your name in
  place of "minime" if you set "tmux.server".
- Inside another tmux server "mm" stops with an error. Run it in a terminal
  outside tmux.
- "mm" finds its tmux server through "TMUX_TMPDIR". Use the same value in
  every terminal, or set it in none.
- The picker shows the sessions first. Tab switches it to the tickets
  and back.
- "create a new session for a ticket" in the session list asks for the ticket
  and then for the directory. The new session first runs "/mm:link-ticket".
  This brings the current data of the ticket into minime and links the
  session.
- The key "new-session-commands" in the config file adds your own commands to
  the lists. In the session list a command with "{ticket}" asks for the ticket
  and then for the directory. Choose a ticket or type one. The session is
  linked if minime holds the ticket. Otherwise it starts without a link. The
  prompt can then ask the agent to run "/mm:link-ticket".
- Type to filter the rows of a list. Type "+" to see its commands.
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
  between the live and the stopped ones. The top one starts next. Enter
  starts the chosen one at once.
- Ctrl-X forgets a pending or a stopped session. It works in the sessions
  view and in the list of a ticket. It does nothing on a live session.
  The transcript of Claude Code stays. The ticket stays too, and the Jira
  watcher adds no new session for it.
- "forget this ticket" in the list of a ticket removes the ticket. The Jira
  watcher can add it again with a new session after its next update in Jira.
  It can also do so without a new update if the last one is less than about
  36 minutes old. A sync by an agent adds it again too. To drop the work,
  forget only the session and keep the ticket.
- The tmux status line counts the asking sessions and the ready
  sessions that you have not seen yet. It leaves out the session that
  the terminal shows.
- Inside a session, "/mm:link-ticket PROJ-1234" links the session
  to the ticket.
- Inside a session, "/mm:unlink-ticket" unlinks the session
  from its ticket.
- Inside a session, "/mm:set-priority major" sets the priority of the session.
  The priority of a linked ticket wins over it.
- Inside a session, "/mm:sync-ticket PROJ-1234" gives minime the current data
  of the ticket. The agent fetches it with its own tools. So this works for
  any tracker that the agent can read. minime adds the ticket or updates it
  at its next refresh. It never replaces newer data with older data. The
  skill does not link the session. The Jira watcher starts no session for a
  ticket that you added this way.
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
  refreshes soon after the request. It then starts the session within
  "max-live-sessions". You can also start it in the picker.
- With "background-watcher: false" the next "mm" command applies the request.
  Only you can then start the session.
- minime drops a request if its directory is not allowed or does not exist. It
  also drops one with a ticket that it does not hold. Neither you nor the agent
  gets a message.
- The Jira watcher removes a pending session of an agent if its ticket is done
  or not assigned to you.
- A request can have a key. The key names the work, such as "PROJ-1234 fix
  app". minime adds one session per key, whichever agent sends it. So a loop
  that sees the same message twice adds no second session. A request without a
  key always adds a session.
- The agent chooses the key, or you name one in the description. The same work
  must always give the same key. So a key holds no date, no time and no random
  value.
- After you forget the session, a repeated request with its key adds it again.
  If the session has already run, it then fails to start. Claude Code still has
  its transcript and refuses the ID. Name another key for such work or ask for
  a request without a key.
- The first message can have at most 8192 bytes.
- The preview of a pending or stopped session shows which session added it and
  when.
- If the directory or the first message is missing, the agent asks you. An
  unattended loop can then stop until you answer. So tell the agent in its
  instructions what to do with a message that names no directory.

An unattended agent must not stop at a permission dialog. So allow the two
skills in the settings of Claude Code in the container:

```
{
  "permissions": {
    "allow": ["Skill(mm:add-session)", "Skill(mm:sync-ticket)"]
  }
}
```

The agent also needs the permission for the tools that read your tracker.

Warning: such a session starts without you. Its first message comes from an
agent, and that agent can have read text of other people. So list only
directories where this is safe.

## Background watcher

The background watcher is one "mm" process. The setup of the tmux server
starts it. The picker runs this setup if the server does not have it yet.
"mm tmux setup" always runs it. The process ends with the tmux server, so
there is nothing to install. It works on Linux only.

It works after each event of a session and does this:

1. It refreshes the sessions.
2. At its start and every 5 minutes it adds new Jira tickets that are
   assigned to you. Your rules decide which tickets it adds and which of
   them get a pending session. It skips a ticket that matches no rule.
   It ignores tickets that you created and done tickets. It removes a
   pending session when its ticket is done or no longer assigned to you.
   The ticket goes away too if it has no other session.
3. It starts the pending sessions until "max-live-sessions" sessions run.
   Tickets with a higher priority come first, then older tickets.

A ticket is new when "mm" does not hold it. So an old ticket is new too
after any update, such as a comment or a bulk edit. Add rules with the
action "skip" for the tickets that a later rule must not add.

The section "watchers" of the config file holds the rules. Without the
section no ticket arrives by itself. The pending sessions still start. The
comments in the example config explain the keys. "mm config init" writes that
example, but it leaves an existing file as it is. The example is also in
"internal/cli/config.example.yaml".

Warning: other people can write the title and the labels of a ticket. A
pending session starts without you, and a rule can put such text into
its prompt or its directory. So use only "{ticket}" in a prompt. Use a
strict pattern for a part of a directory, such as "[a-z0-9-]+". "mm" does
not check the text.

While the tmux server of "mm" does not run, no new ticket arrives. The
next start of the process finds the missed tickets.

The process gets its environment from the tmux server. A session that
starts by itself needs the "PATH" there to find "curb". Without "curb"
the session stays pending and "watcher.log" names the cause.
"SSH_AUTH_SOCK" is the path of the socket of your SSH agent. Such a
session gets the value from the start of the process. Some systems change
this path at each login. Restart the tmux server then.

After a crash nothing starts the process again by itself. The picker does
not check for a crash. Run "mm tmux setup" to start it.

Errors go to the file "watcher.log" in the data directory.

If the rules fail for a ticket, "mm" adds the ticket without a session.
The log shows this error once. Start the session by hand then.

To pause the background watcher, set "background-watcher: false" in the
config file. The process ends at once. Set "true" and open the picker to
start it again. The example config lists the effects.

### Remove an old timer

Version 0.15.0 and older ran the watchers from a systemd user timer. If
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
3. Stop the automatic starts. Otherwise a pending session starts when you
   end another one. If your old version is 0.15.0 or older, run
   "mm watcher uninstall" if its timer is installed. With a newer version
   set "background-watcher: false" in the config file.
4. End all sessions. A running container keeps the older "mm" and its
   plugin. You can resume all sessions after the update.
5. Run the installed "mm" once in a terminal outside tmux. It reads the last
   events of the ended sessions. Then close every open picker.
6. Run "mm --version". If it prints a version before 0.15.0, follow
   "Update from a much older version" below first. That section also
   helps if you already installed a version that is too new.
7. Run "make install".
8. If your old version is 0.15.0 or older, change the config file as
   described in "Move the session limit" below. That also turns the
   background watcher off.
9. Open the picker. Forget the pending sessions that you do not want.
10. Set "background-watcher: true" and open the picker again. The pending
    sessions then start by themselves. Leave out this step to start each one
    by hand.

### Move the session limit

Versions after 0.15.0 need the key "max-live-sessions" at the top level of
the config file. "mm" fails until you change the file:

1. Set "background-watcher: false". Step 10 of "Update" turns it on again.
2. If the file has the section "watchers", move the key from there to the
   top level. Otherwise add "max-live-sessions: 5" at the top level.

Version 0.15.0 and older started pending sessions by themselves only with the
timer and the section "watchers". The background watcher needs neither. It
also starts pending sessions from before the update.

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

Install each version of the list that is newer than yours, in the order of
the list:

1. Run "git fetch --tags" and then "git checkout v0.15.0" with the tag
   of the version.
2. Follow the section "Update" of the README there. Leave out its steps 1
   and 2.

Then run "git switch master" and update as described above.

Did you already install a version that is too new? "mm --version" does not
help then, because it prints the new version. Run "mm" in a terminal
outside tmux. If it reports the field "ticket-session-prompts", rename the
key to "new-session-commands". Its entries stay the same. If it reports
"max-live-sessions", follow "Move the session limit" above. Then run "mm"
again.

The versions before v0.14.0 know only the old key and no "show-in". If you
renamed the key, change it back before you go on with one of them. Remove
"show-in" from its entries too.

The versions before v0.15.0 do not know the key "allowed-directories".
Remove it before you go on with one of them. No version of the list knows
the key "background-watcher". Remove it too. No version of the list knows
"max-live-sessions" at the top level. Move it back into the section
"watchers". If the file has no such section, remove the key.

Look for these signs:

- "mm" reports the wrong schema version 1. Go on with v0.10.2 of the
  list.
- "mm" reports the wrong schema version 2. Go on with v0.11.0 of the
  list.
- "mm" reports the wrong schema version 3. Go on with v0.14.0 of the
  list.
- "mm" reports the wrong schema version 4. Go on with v0.15.0 of the
  list.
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
3. Remove the line from "~/.tmux.conf" by hand.
4. Remove the systemd timer if an old version installed it. See "Remove an old
   timer".

The data directory stays.

## License

minime is under the MIT license. The file "LICENSE" holds its text.
