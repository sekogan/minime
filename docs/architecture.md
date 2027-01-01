# The architecture of minime

This document states the founding decisions of minime and the reason
for each. It is for a developer who is about to change the code. It
says which shape the code has and which changes would break that shape.
The shape changes only by an explicit design decision. Such a decision
changes this document in the same commit.

## What minime is

minime is a tool for building a personal software factory. It runs and
tracks many Claude Code sessions for one user.
Its CLI is "mm". "mm" is a thin layer over tmux and fzf. It also uses
the hooks of Claude Code. "mm" adds the model of sessions and
tickets and the rules about them.

Terms:

- session: one Claude Code conversation
- instance: one running Claude Code in its own tmux window
- start command: the command from the config that starts Claude Code. It
  decides whether an instance runs in a container
- instance side: Claude Code and each "mm" that its hooks and agents run
- foreground session: the session that the window of an instance shows
- ticket link: the connection of a session to one ticket
- free session: a session linked to no ticket
- pending session: a session that waits for its first start
- starter: the part that starts pending sessions without the user
- cleaner: the part that deletes old sessions and tickets without the user
- background watcher: the "mm" process that runs the refresh, the starter and
  the cleaner
- bridge directory: a directory on the host that belongs to one instance. Its
  container gets it read-write
- store: the SQLite database on the host that keeps the model
- refresh: the step that applies new log lines and tmux to the model
- plumbing command: an "mm" command that only other programs call

minime has no service that the user manages. Most commands do their work
and end. One background watcher runs for each tmux server. "mm" starts it
when it sets up the server. It ends with the server.

No command needs the background watcher. A command that reads the model
brings it up to date itself. Reason: the background watcher can crash. The
user can also turn it off. It only covers the time in which the user runs
no command.

This breaks the shape:

- a second process that stays in the background
- a command that works only while the background watcher runs
- a command that asks the background watcher for data
- derived state of the host kept outside the store between commands
- an own window list, menu or terminal handling in place of tmux or fzf

## One static binary

One static binary runs on the host. The instance side runs the same
file. The binary also embeds the Claude Code plugin. Before a start, "mm"
writes the plugin to a directory of its version. The plugin directory
links to the binary. A container gets both read-only.

Reason: the instance side needs "mm" for the hooks and to link a
session to a ticket. One binary means one build and one install. A
static binary runs in any container image of the same operating
system and CPU architecture as the host. The read-only mounts keep
a container from changing the binary and the plugin. The embedded
plugin always matches the binary. So the user never installs the
plugin. A second program for the container would break this. So would
a build with cgo. So would a plugin that the user installs apart from
"mm".

## The model holds the rules

"internal/model" holds the sessions, the tickets and the instances. It
also holds the rules about their states and the "unread" flag. Every
change of a session or an instance is a method or a function of it. The
model does no I/O and no formatting. The model does not find the state of
a running session. The instance side does this.

Several parts update a ticket, and their data can arrive late. The update
time of the tracker decides which data is newer, not the order of the
writes. The model holds this rule. Every write of a stored ticket follows
it.

Every part that unlinks, removes or deletes a session also updates its ticket
in the same locked change. The model holds the rule for this update. Reason: a
ticket without sessions still needs an age, and its sessions can no longer give
it.

The user can remove a session or a ticket and restore it again. A removal
deletes nothing. A removed session takes part in no workflow except the
deletion of old sessions. So each part that reads sessions leaves out the
removed ones, unless the user asked to see them.

Every part that adds or links a session also restores its ticket in the same
locked change. So does every part that starts or restores a session. The model
holds the rule for this. Reason: the user must find a live session under its
ticket.

The model holds no object whose life cycle the user must manage by
hand. An instance can hold several sessions. At most one of them is the
foreground session.

Reason: several parts of the code change sessions. Examples are the
refresh, the starter and the picker. If each held its own copy of a
rule, the copies would start to differ. The model keeps each rule in one
place. The model is kept apart from its presentation. So the look of the
picker can change without a change of a rule. A model without I/O is
tested with plain values. minime exists to take work off the user. An
object that the user must create, track and remove by hand adds work
instead.

This breaks the shape:

- code outside "model" that sets a field of a stored session or instance
- a rule about states in the picker
- an agent or a dialog in the model
- a write of a stored ticket that skips the rule about its update time
- a deletion, a removal or an unlink of a session without the update of its
  ticket
- a workflow that uses a removed session
- a session that is not removed in a removed ticket
- a model object whose life cycle the user must manage by hand

## Layers

The code follows the ports and adapters architecture. The packages
have these roles:

- the domain model "model"
- the application layer "track", "launch", "picker", "errorlog" and "watch"
- the adapter "store" for the database of the model
- "writeback", a cache of the objects that one transaction changes
- the adapter "bridge" for the bridge directories
- the adapters "tmux" and "fzf" for programs
- the adapter "dirs" for the directories of the user
- the adapter "notify" for changes of files
- the adapter "process" for locks and other processes
- "plugin" with the Claude Code plugin
- the composition root "cli" that builds every part and connects them
- "cmd/mm" that only calls "cli"

An application package declares the interfaces it needs. These
interfaces are its ports. It imports only the model. Only "track" also
imports "writeback". An adapter implements ports and imports at most the
model. "writeback" imports only the model.

The application layer runs no program, opens no file and reads no
environment variable. It does not read the system clock. Neither does
the model. The caller passes the current time in.

Reason: the rules can then be tested with fakes written by hand. Such a
test needs no tmux, no files and no clock. Every test runs in parallel.
A parallel test cannot set environment variables. An adapter can change
without a change of the application layer.

"track" brings the model up to date. It does not depend on "picker".
The picker calls the refresh only through an interface that it
declares. Reason: the refresh must work without the picker. A tmux
hook uses "track" without the picker.

This breaks the shape:

- an application package that imports an adapter
- an application package that imports another application package
- an adapter that imports an application package
- a call of the clock or of the environment inside the model or the
  application layer
- a concern of the picker inside "track"

## What mm tracks

"mm" tracks only the instances that it starts. Reason: an instance that
the user starts in another way has no bridge directory. It reports
nothing to "mm". For "mm" it is a black box.

"mm" tracks every session that runs in a tracked instance. A session
enters the model when "mm" starts it. It also enters the model when a
tracked instance switches to it, for example by "/resume" or "/clear".
This holds for a session that the user created outside "mm" too.
Reason: the user switches sessions inside an instance. The picker must
still show the session that each tracked instance runs.

There is one exception. A session that is new to the model is not tracked
if its instance has no session in the model. Reason: the model then knows
no directory for it.

A session can also enter the model as pending, before it has an
instance. A tracked session asks for it. Reason: an agent can find work
before there is room for one more instance. The store keeps the work until
then.

Background agents of Claude Code must be off in every instance. "mm" turns
them off itself. Reason: the bridge log does not say whether a session runs
in the window or in the background. "mm" could then take a background session
for the foreground session. The window moves and the picker would use the wrong
session.

This breaks the shape:

- the tracking of an instance that "mm" did not start
- a session that enters the model in another way
- an instance with background agents turned on

## Automatic starts

Only the starter and the user start a pending session. The starter keeps
to a limit of instances and to a limit of starts in a period of time. No
limit blocks the user. Only the background watcher runs the starter.

Reason: one place then decides how many sessions start without the user.

The limit of instances counts each one until its window has no live pane. It
does not count live sessions. Reason: an instance can report a false end of its
session. It cannot hide its window.

A start of a pending session fails if its program ends before the log has a
line. The session then waits again. The starter pauses after several failed
starts in a row. The pause does not block the user. Reason: a fault of the host
must not use up the waiting sessions.

A session with a line in its log never waits again. Reason: it may have done
work. A second run could repeat that work.

This breaks the shape:

- another part that starts a session without the user
- a limit that blocks a start by the user
- a count of running instances that a line of the bridge log can change
- a session that waits again after its log had a line

## Automatic deletions

Only the cleaner deletes a session or a ticket because of its age. Only the
background watcher runs the cleaner. The cleaner and the picker use the same
age.

Reason: the user should not have to clean up by hand. One place then decides
what goes away without the user. The user sees in the picker how old an object
is for the cleaner.

This breaks the shape:

- another part that deletes an object because of its age
- an age in the picker that differs from the one of the cleaner

## No issue tracker

minime knows no issue tracker. An agent reads the tracker with its own
tools. It gives minime the tickets and the pending sessions through the
bridge.

Reason: each user has another tracker and other rules for new work. The
agent gets such rules as instructions.

This breaks the shape:

- a client of an issue tracker in "mm"
- a rule in the config that depends on a tracker

## The start command

The config holds the start command. "mm" knows no container tool. It gives the
command the paths and the variables that the instance side needs. A container
gets all of them. Each path is the same there as on the host.

"mm" also sets the variables in the environment of the start command. The
instance side finds its bridge directory only through its variable.

Reason: each user has another way to isolate agents. With the same paths on
both sides an instance works the same with and without a container.

No shell runs the start command. Reason: an agent can write the first message
of a session. A shell could run a part of it on the host.

Without a container an agent can change everything that the user can change.
This includes the store and the binary. The user takes this risk with the
choice of the start command. The rules below about what an instance cannot do
then hold only for "mm" itself.

This breaks the shape:

- a flag or a rule for one container tool in the code
- a shell that "mm" itself starts for the start command
- an instance side that works only in a container
- a fixed path in a container

## The bridge

Each instance has its own bridge directory. It is a directory on the
host. A container of the instance gets it read-write and sees no other
writable data of minime. The instance side appends lines to one log there.
The host side only reads the log. Only the host side reads and writes the
store.

The log is the public interface of the instance side. It says which state the
session has and whether a turn runs. How the instance side finds this is
private to it. The host decides what a line changes in the
model. It checks the state in a line but does not compute it. The host
knows the instance from the directory, not from the line.

Reason: the store is shared by all instances. An instance that wrote
it could change the sessions of other instances. It would also need the
lock of the database across the container boundary. An append to a file
of its own needs neither.

Reason for the state in the line: only the hooks of Claude Code show what
its agents do. The rules about them change with Claude Code. Such a change
must not need a new log field or a change on the host. The instance side
may keep short-lived data for its hooks in the bridge directory. Such
data belongs to a running instance and not to the store. A loss of it may
harm only what "mm" shows about the sessions of that instance. The
instance side never reads the log back.

The instance side reports facts about its own instance. It can also report the
data of any ticket. Reason: a ticket belongs to no instance, and an agent
can read the tracker with its own tools. The instance side never reads or
writes the store. A container cannot change the binary or the plugin.

The instance side can also request a pending session. The host checks the request
and can refuse it. A repeated request adds no second session. Reason: an agent
is not trusted, so only the host can limit it. The agent gets no answer, so it
must be able to ask again.

No log line is applied twice. The read offset is part of the
model. It is written in the same locked change as the effects of the
lines. Reason: many short "mm" processes refresh at the same time. Each
of them must see where the last one stopped.

One bad line does not stop the refresh. The refresh skips it and reports
it. Reason: the log of one instance must not block the other instances.
The host checks each line itself, even if "mm" on the instance side checked it
before. Reason: an agent can write to the log without "mm".

An applied line stays in the log. A refresh may read it again to find the
session that an instance still runs. Reason: the model keeps one instance
per session, but two windows can run the same session. A refresh may also
find in the log whether a turn ran when a window vanished. Reason: only
this rare moment needs it, so the model does not keep it.

This breaks the shape:

- a hook that reads or writes the store
- a rule of the host about agents or dialogs
- a use of private data of the instance side on the host
- an instance side that reads the log
- a line whose content decides which instance it belongs to
- a request of an instance that the host applies without its own checks
- an offset kept outside the model
- a refresh that fails on a bad line
- a change of the model by a log line that was read before that locked
  change

## tmux knows what runs

tmux is the source of truth for which instances run. The model follows
tmux and the bridge logs at each refresh.

Reason: a hook can be missing. A killed instance fires no hook at all.
tmux always knows which panes exist.

All instances run in one tmux server. The config file names it. Every
command passes this name to tmux. The terminal of the caller never
selects the server. Reason: a refresh on another server sees no panes. It
would stop the live sessions and remove their bridge directories.

"mm" creates the tmux sessions and places the windows by the ticket links
of their foreground sessions. It moves a window only when the ticket of the
foreground session changes. A window that the user moved stays there
until then. Reason: the user may arrange the windows by hand. "mm" must
not undo that.

tmux records for which ticket "mm" placed a window. The model stores
nothing about tmux sessions and no ID that tmux assigns. Reason: a stored
copy of the layout could differ from tmux. An ID that tmux assigns is not
stable across a restart of the tmux server.

A command that starts, resumes or shows an instance refreshes the
model first. The background watcher does not replace this refresh.
Reason: the stored model can be old. "mm" never starts a second instance
for a session. It must also not show a window that is gone.

This breaks the shape:

- a start or a show of an instance without a refresh first
- a command that uses the tmux server of its terminal
- a move of a window whose ticket did not change
- a tmux session name stored in the model
- a pane ID stored in the model

## The store

The model is kept in one SQLite database on a local disk. Every change
of the model is one write transaction. This is a locked change. It holds
the write lock of the database. No two changes run at once. Each change
sees the result of the change before it. A read does not wait for a
running change. It sees the last commit.

Reason: many "mm" processes run at the same time. They are the picker,
the commands that fzf calls back, the tmux hooks and the background
watcher. A crash inside a change must not leave half of it. SQLite needs
no server. A server would be a service that the user must manage.

Some changes may change the same object more than once. Such a change
collects its writes in "writeback". Every other change calls the store
directly. Reason: without "writeback" such a change would write the same
object again and again.

A power loss can drop the last commits. The database then holds an
earlier model. No action outside the database may rely on a commit that
survives. Such an action is the start of a window or the removal of a
bridge directory. The next refresh must work whether the commit or the
action is lost. Reason: a commit that waits for the disk makes every
change slower. A lost change costs the user little.

This breaks the shape:

- a second database or a second lock for a part of the model
- a refresh that fails for good after a lost commit
- a store on a network file system

## Locked changes

A start writes the session, creates the bridge directory and opens the
window. All three happen inside one locked change. Reason: a refresh
can run at any time. It removes a bridge directory whose instance has
no live pane. It stops a session whose instance has no live pane. One
locked change keeps a refresh from seeing either before the window is
open.

A locked change never waits for the user or the network. It may call
tmux only with a deadline. Reason: every other change waits for the
lock. A user who keeps a menu open would block them all. A tmux server
that does not answer would do the same without a deadline.

A step may therefore act on objects that it loaded earlier. Its later
locked change checks that input again or is safe to repeat. Reason:
another "mm" may change the model between the load and the change.

This breaks the shape:

- a window opened outside the change that writes its session
- a locked change that trusts an earlier load without a check
- a network call or a show of a window inside a locked change

## The picker

The picker is one "mm" process. It shows each menu in fzf. fzf never
acts on a choice. It reports the choice and ends. The picker then acts
on the choice itself and may show the next menu. Reason: a
command that fzf starts gets the terminal of fzf as "/dev/tty". tmux
refuses to attach a client on that terminal. The picker process keeps
the real terminal of the user.

fzf calls "mm" back through plumbing commands only for the preview and
the directories. A call from fzf keeps no state between calls outside the
store. Reason: each call is a new process.

The picker process keeps the rows and the preview of an open list up to
date. It finds each change itself. Reason: another process can change
the model in any command. No writer has to know about open lists.

The list of errors has a command of its own. The picker does not know the
errors. The package "picker" holds both, because they share the menus and the
cleaning of text. The list of errors keeps the rows and the previews that it
opened with. Reason: Enter dismisses exactly the errors that the user saw.

The package "picker" does not know whether it runs inside tmux. The
tmux adapter handles the difference. Reason: the picker must work the
same in a tmux popup and in a plain terminal.

This breaks the shape:

- state that one call from fzf keeps for the next outside the store
- an open list that depends on a message from the process that changed the
  model
- an fzf binding that runs "mm" to act on a choice
- an application package that checks whether it runs inside tmux

## Settings and the environment

The code holds no local path and no personal detail of a user. Only
"cli" reads settings. They come from the config file
"minime/config.yaml" under the user config directory. The application
layer reads no file and no environment variable. Reason: the
repository is shared. The values differ per user. A constant in a
compiled binary needs a new build to change.

## Errors

A required input that is missing is an error. There is no silent
fallback. Reason: a fallback hides a wrong setting or a coding error.
The user then sees strange behavior far from its cause. A warning
followed by the old behavior is such a fallback too.

## Text from outside

Text from Claude Code, agents, the window of an instance and the names
of directories is untrusted. It can hold line breaks, control characters
and escape sequences. The picker cleans such text at one place. It does
so just before the text goes to the terminal. The model and the store do
not clean text.

Reason: a row of fzf is one line with hidden fields. Outside text
could break a row or change the terminal. One place for the cleaning
keeps the rule the same for every row and every preview. A new row
that prints outside text without the cleaning breaks this.

## Tests

No test needs a container, the network or the tmux server of the user. A
test that needs tmux starts a private tmux server. The application layer
gets the command that starts an instance as a value. So a test can
replace it with a stand-in program. Reason: the development container
has no container runtime. A test must never disturb the real sessions of
the user. A test that needs a container tool or a real Claude Code breaks
this.
