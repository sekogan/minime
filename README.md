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

4. Create the config file "minime/config.yaml" in the user config
   directory. That is "$XDG_CONFIG_HOME/minime/config.yaml". If
   "XDG_CONFIG_HOME" is unset, the file is
   "~/.config/minime/config.yaml". Each "mm" reads the file when it
   needs it. A change takes effect without a restart of tmux. A missing
   file, a missing required key and an unknown key are errors.

   ```yaml
   # Required. The access to Jira.
   jira:
     # "https://api.atlassian.com/ex/jira/" and the cloud ID of step 3.
     url: https://api.atlassian.com/ex/jira/<cloud ID>
     # The email of your Atlassian account.
     user: user@example.com
     # The path of the token file of step 2.
     token-path: /home/user/.config/minime/jira-token

   # Optional. The project masks, in order.
   project-masks:
     - "acme-*.repo"
     - "*.git"

   # Optional. The session prompts, in order.
   ticket-session-prompts:
     - name: develop
       prompt: /start-ticket-dev {ticket}
     - name: review
       prompt: |
         Review {ticket}.
   ```

   The picker shows the project of each session. The project comes
   from the last part of the session directory. A mask holds exactly
   one "*". All other characters are plain. A mask matches a name that
   has its text before and after "*" and something between. The text
   that "*" matches is the project. The first matching mask wins. With
   no matching mask the project is the whole name. For example, the
   mask "acme-*.repo" turns "acme-api.repo" into "api". Without the key
   "project-masks" the masks are "*.git". An empty list turns the masks
   off.

   Each session prompt adds a row "create a new session: <name>..." to
   the screen of a ticket. The new session gets the prompt as its first
   message. The order of the list is the order of the rows. Two prompts
   must not have the same name. "{ticket}" in a prompt stands for the
   ticket ID. No other "{...}" is allowed. A prompt must not end in
   ";".

   minime keeps its data in "$XDG_DATA_HOME/minime". If "XDG_DATA_HOME"
   is unset, the data goes to "~/.local/share/minime".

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
4. Run "mm --version" and note the version.
5. Run "make install". Running sessions keep the old binary until they
   end.
6. If step 4 printed a version before 0.8.0, follow "Move the settings
   into the config file".

### Move the settings into the config file

Since version 0.8.0 "mm" reads its settings from the config file. It does
not read the "MINIME_*" variables any more. If you update from an older
version:

1. Create the config file as in step 4 of "Install".
2. Copy the value of each variable that you set:

   | Variable | Key |
   |---|---|
   | "MINIME_JIRA_URL" | "jira.url" |
   | "MINIME_JIRA_USER" | "jira.user" |
   | "MINIME_JIRA_TOKEN_PATH" | "jira.token-path". Write the full path. "mm" does not expand "~" |
   | "MINIME_PROJECT_MASKS" | "project-masks". Write each mask between the ":" as one item of the list. Write "[]" for an empty value |
   | "MINIME_TICKET_SESSION_PROMPT_<N>" | "ticket-session-prompts". Write one item for each variable, in the order of the numbers. "name" is the text before the first "=". "prompt" is the text after it |

3. Remove the variables from the environment.

### Install a certain version

A version 0.x.0 can change the settings or the data. Its README then
describes how to move them. The README of the next version 0.x.0 no
longer does. So do not skip such a version. Install the last 0.x.* of it
by its tag. Move the settings or the data. Then update further.

1. Run "git fetch --tags". "git tag" then lists the versions.
2. Run "git checkout" with the tag, such as "git checkout v0.8.0".
3. Follow the section "Update" of the README there. Leave out its steps 1
   and 2.
4. Run "git switch master" before the next "git pull".

## Uninstall

Run "make uninstall" with the same "PREFIX". It removes the binary.
The data directory stays. Remove the line from "~/.tmux.conf" by hand.

## License

minime is under the MIT license. The file "LICENSE" holds its text.
