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
4. Run "mm --version". If it prints a version before 0.8.0, follow
   "Update from a much older version" below first.
5. Look for the file "model.db" in the data directory. Older versions kept
   the sessions and the tickets in JSON files. If "model.db" is missing,
   do not go on with step 6. Follow "Move old data into the database"
   instead.
6. Run "make install". Running sessions keep the old binary until they
   end.

### Move old data into the database

These steps replace step 6 of "Update" once. The new "mm" does not read
the JSON files. It fails and changes nothing until you import them. Use
other paths below if you set "PREFIX". Run the commands in the
repository.

1. Do steps 1 to 5 of "Update" if you did not do them yet.
2. Build the last version that reads the JSON files. It becomes the
   command "mm-json". The build uses a temporary directory and leaves
   your files and your branch alone.

   ```
   W="$(mktemp -d)" &&
     git worktree add --detach "$W/minime" v0.8.1 &&
     make -C "$W/minime" build &&
     install -m 0755 "$W/minime/bin/mm" ~/.local/bin/mm-json &&
     git worktree remove "$W/minime" &&
     rmdir "$W"
   ```

   Use this build even if the installed "mm" is older. An older "mm"
   can fail in step 6 after a power loss.
3. Exit Claude Code in each window. Save other work in tmux.
4. In a terminal outside tmux: `tmux kill-server`
5. Check that no session container runs: `podman ps`
6. Mark all sessions as stopped: `~/.local/bin/mm-json tmux status`.
   If it cannot read a log, it says so once. Then run it again.
7. Install the new version: `make install`
8. Import the data:

   ```
   D="${XDG_DATA_HOME:-$HOME/.local/share}/minime"
   go run ./cmd/mm-import "${D:?}"
   ```

9. Check: `~/.local/bin/mm tmux status`
10. Start tmux. Look at the sessions and the tickets in the picker.

If the import names live sessions, repeat steps 4 to 6 and then step 8.

### Remove the old data

The old files stay in "json-backup". Remove them after some weeks:

```
D="${XDG_DATA_HOME:-$HOME/.local/share}/minime"
rmdir "${D:?}/tickets/moved-to-model.db" "${D:?}/tickets" &&
  rm -r "${D:?}/json-backup" "${D:?}/lock" &&
  rm ~/.local/bin/mm-json
```

Remove the directories "sqlite-backup-*" there too, if there are any.

### Go back to the JSON files

You can go back until you remove the old data. "mm" then loses all
changes made after the import. The Claude Code transcripts stay.

1. Stop everything with steps 3 to 5 of the import.
2. Move the database away and the old files back:

   ```
   D="${XDG_DATA_HOME:-$HOME/.local/share}/minime"
   B="${D:?}/sqlite-backup-$(date +%Y%m%d-%H%M%S)"
   mkdir "$B" &&
     mv "${D:?}"/model.db* "$B/" &&
     rmdir "${D:?}/tickets/moved-to-model.db" "${D:?}/tickets" &&
     mv "${D:?}"/json-backup/* "${D:?}/" &&
     rmdir "${D:?}/json-backup"
   ```

3. Install the old version: `install -m 0755 ~/.local/bin/mm-json ~/.local/bin/mm`
4. Check: `~/.local/bin/mm tmux status`

### Update from a much older version

Version 0.8.0 moved the settings from environment variables into a config
file. This README no longer describes that step. So install v0.8.1 first:

1. Run "git fetch --tags" and then "git checkout v0.8.1".
2. Follow the section "Update" of the README there. Leave out its steps 1
   and 2.

Then run "git switch master" and update as described above.

## Uninstall

Run "make uninstall" with the same "PREFIX". It removes the binary.
The data directory stays. Remove the line from "~/.tmux.conf" by hand.

## License

minime is under the MIT license. The file "LICENSE" holds its text.
