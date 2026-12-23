# minime

minime helps one user work with many Claude Code sessions at once. The
goals of minime are:

- to show at once which sessions need the user's attention
- to tie sessions to tickets so the user finds them by ticket ID or title
- to let the user find past tickets and sessions and resume them
- to help the user manage agents, such as stopping or updating them
- to take routine steps of a workflow off the user
- to cut context switches and distractions

Its command is "mm".
Each session runs in its own tmux window and in its own curb container.
A session can be tied to a Jira ticket.

## Requirements

- Go, to build "mm"
- tmux and fzf on the host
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
   | "jira.url" | required. "https://api.atlassian.com/ex/jira/<cloud ID>" |
   | "jira.user" | required. The email of your Atlassian account |
   | "jira.token-path" | required. The path of the token file |
   | "project-masks" | optional. The masks that take the project out of a directory name |
   | "ticket-session-prompts" | optional. The first messages of new sessions of a ticket |

   Each "mm" reads the file when it needs it. A change takes effect
   without a restart of tmux. A missing file is an error. So are a
   missing required key and an unknown key.

   minime keeps its data in "$XDG_DATA_HOME/minime". If "XDG_DATA_HOME"
   is unset, the data goes to "~/.local/share/minime". The sessions and
   the tickets are in the SQLite database "model.db" there. This
   directory must be on a local disk. A network file system does not
   work. "mm" does not detect it.

   The files "model.db-wal" and "model.db-shm" can exist beside the
   database. They are a part of it. Never delete or copy one of the
   files alone.

5. Add these lines to "~/.tmux.conf". Use the path that "make install"
   printed if you set "PREFIX".

   ```
   run-shell "$HOME/.local/bin/mm tmux setup"
   set -g status-left-length 40
   ```

   The second line is optional. By default the tmux status bar cuts a
   session name after 9 characters. A ticket ID with a few key words is
   longer.

   "mm tmux setup" puts a counter in front of "status-right". Keep the
   line after any line that sets "status-right".

6. Restart the tmux server.

## Use

- The prefix key and then "j" open the picker. "mm" in a terminal
  opens it too.
- The picker shows the sessions first. Tab switches it to the tickets
  and back.
- The tmux status line counts the asking sessions and the ready
  sessions that you have not seen yet. It leaves out the session that
  the terminal shows.
- Inside a session, "/minime:ticket PROJ-1234" ties the session to
  the ticket.
- Inside a session, "/minime:unticket" unties the session from its
  ticket.

## Update

Leave out steps 1 and 2 if you checked out a tag.

1. Run "git pull".
2. Read this section again in the new README. It can name versions that
   you must not skip. Then go on with step 3 there.
3. Close every open picker.
4. Run "mm --version". If it prints a version before 0.9.0, follow
   "Update from a much older version" below first. That section also
   helps if you already installed a version that is too new.
5. Run "make install". Running sessions keep the old binary until they
   end.

This version needs schema version 2 of the database. A database of version
0.9 has schema version 1. "mm" then prints an error that names the command
"mm store upgrade". Run it once. You can also install and upgrade at once:

```
make install && "$HOME/.local/bin/mm" store upgrade
```

The command fails if the database needs no upgrade. It changes nothing
then. Sessions keep running, and tmux needs no restart.

The upgrade keeps the old database as "model-v1.db" in the data
directory. "mm" never deletes this copy. Delete it when you do not need
it any more. To go back to the old version:

1. Close every open picker. Run "tmux set-option -g status off" to stop
   the counter.
2. Move "model.db" away. Move "model.db-wal" and "model.db-shm" too, if
   they exist.
3. Rename "model-v1.db" to "model.db". A tmux hook can create an empty
   "model.db" after step 2. Replace that file.
4. Run "git checkout v0.9.1" and then "make install". Run
   "git switch master" before the next "git pull".
5. Run "tmux set-option -g status on".

The changes since the upgrade are lost then.

### Update from a much older version

Some versions change the settings or the data. Later versions no longer
help with such a change. So do not skip the versions of this list:

- v0.8.1: the settings move from environment variables into the config
  file.
- v0.9.1: the sessions and the tickets move from JSON files into the
  database.

Install each version of the list that is newer than yours, in the order of
the list:

1. Run "git fetch --tags" and then "git checkout v0.9.1" with the tag
   of the version.
2. Follow the section "Update" of the README there. Leave out its steps 1
   and 2.

Then run "git switch master" and update as described above.

Did you already install a version that is too new? "mm --version" does not
help then, because it prints the new version. Look for this sign:

- The picker is empty, and the data directory holds "tickets/*.json" or
  "sessions/*.json". "mm" did not look for these files and made an empty
  database. Move it away with the steps below. Then go on with v0.9.1 of
  the list.

1. Close every open picker and end all sessions.
2. Run "tmux kill-server". Otherwise the status line of tmux makes a new
   empty database.
3. Move the files of the database away together:

   ```
   D="${XDG_DATA_HOME:-$HOME/.local/share}/minime"
   B="${D:?}/sqlite-backup-$(date +%Y%m%d-%H%M%S)"
   mkdir "$B" && mv "${D:?}"/model.db* "$B/"
   ```

## Uninstall

Run "make uninstall" with the same "PREFIX". It removes the binary.
The data directory stays. Remove the line from "~/.tmux.conf" by hand.

## License

minime is under the MIT license. The file "LICENSE" holds its text.
