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

Run "git pull" and then "make install". Running sessions keep the old
binary until they end.

## Uninstall

Run "make uninstall" with the same "PREFIX". It removes the binary.
The data directory stays. Remove the line from "~/.tmux.conf" by hand.
