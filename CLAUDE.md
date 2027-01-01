# minime

minime is a tool for building a personal software factory. It runs and
tracks many Claude Code sessions for one user.
Its CLI is "mm". "mm" is a thin layer over tmux, fzf and Claude Code
hooks. A command from the config file starts Claude Code, with or without
a container. One static binary runs on the host and in every container.

## Layout

| Path | Content |
|---|---|
| "cmd/mm" | the program entry. It calls "cli" and nothing else. |
| "internal/model" | sessions, tickets, instances, states and their rules |
| "internal/store" | the SQLite database of the model |
| "internal/writeback" | a cache that collects the changes of one transaction and writes them at its end |
| "internal/bridge" | the log between an instance and the host |
| "internal/track" | brings the model up to date from the logs and tmux |
| "internal/launch" | starts and resumes an instance |
| "internal/picker" | rows, order, preview and the accept decision. Also the list of errors |
| "internal/errorlog" | the errors that the user must see |
| "internal/watch" | the loop of the background watcher, the starter of pending sessions and the deletion of old sessions and tickets |
| "internal/tmux" | tmux adapter |
| "internal/fzf" | fzf adapter |
| "internal/dirs" | finds directories in the file system |
| "internal/notify" | reports changes of files |
| "internal/process" | lock file, end of another process and restart of the own program |
| "internal/cli" | the command table, the settings, the wiring of all parts |
| "plugin" | the Claude Code plugin, embedded into "mm" |
| "docs" | the architecture and the coding style |
| "curb.yaml" | the curb configuration |
| "Containerfile" | the image of the development container |

## Allowed imports

| Package | May import, besides the standard library |
|---|---|
| "model" | nothing |
| "bridge", "launch", "picker", "errorlog", "watch", "writeback" | "model" |
| "track" | "model", "writeback" |
| "store" | "model", "modernc.org/sqlite" |
| "tmux", "fzf" | "model" |
| "dirs", "notify", "process" | nothing |
| "plugin" | nothing |
| "cli" | every package above, "go.yaml.in/yaml/v3" |
| "cmd/mm" | "cli" |

Tests may also import testify.

## Rules for the code

- "model" does no I/O and no formatting. Every change of a stored
  "Session" or "Instance" is a method or a function of "model".
- Code outside "model" reads the fields of a "Session" and an "Instance".
  It does not set them. The doc comments of the two types list the ways to
  change them.
- Only "store" builds a "Session" or an "Instance" from single values. It
  does so only from a row. Tests may build them and set their fields.
- The store calls "Validate" on each value that it reads or saves. A new
  rule about the fields of one value belongs there.
- "track", "launch", "picker", "errorlog" and "watch" are the application
  layer. They run no program, open no file and read no environment variable.
- An application package declares the interfaces it needs. The
  adapters return concrete types. Only "cli" connects them.
- The code that applies bridge logs stays in "track". It does not
  depend on "picker".
- The code holds no local path and no personal detail of a user. Such
  values come from the config file "minime/config.yaml" under the user
  config directory of "os.UserConfigDir". Only "cli" reads it. A
  missing file or a missing required key is an error. An unknown key
  is an error.
- A method that can block takes a "context.Context" first.
- "model" and the application layer do not read the system clock.
  The caller passes the current time in.
- The code knows no container tool. The key "start-command" of the config
  file names it.
- A required input that is missing is an error. There is no silent
  fallback.
- A non-critical feature degrades on a failure. It does not block a
  critical feature.

## The CLI

- A command has two words after "mm": a topic, then an action or a
  property. An action is a verb. A property is a noun.
- A command that only programs call is plumbing. The default help does
  not show it.
- The CLI uses the standard library only.

## Tests

- Tests sit next to the code.
- Every test calls "t.Parallel()" first. There are no exceptions.
- A test that needs files uses "t.TempDir()".
- Assertions use the "require" package of testify.
- Fakes are written by hand, in the test file of the package that
  declares the interface.
- Tests check rules. They do not compare whole rendered texts.
- A test that needs tmux or fzf starts a private tmux server on a
  socket in its own temporary directory. It fails if the program is
  missing. It does not skip.
- No test needs a container or a container tool.

## Docs

Read "docs/coding-style.md" before you write or rename code.

"docs/architecture.md" holds only rules that bind more than one
package. A rule that one package can change alone is an implementation
detail of that package.

## Privacy

- No tracked file and no commit names a company, its products, its
  projects or its ticket keys.
- No tracked file and no commit holds a personal detail of a user.
  Examples are names, emails, hosts and local paths.
- The copyright line of "LICENSE" is an exception. It names the author.
- Examples use neutral values such as "PROJ-1234", "user@example.com"
  and "/home/user".

## Build

| Command | Effect |
|---|---|
| "make build" | builds the static binary "bin/mm" and checks that cgo was off |
| "make test" | runs all tests under a timeout |
| "make lint" | runs golangci-lint |
| "make install" | installs "mm" into "$(PREFIX)/bin" |
| "make next-steps" | prints the steps that follow an installation. "make install" ends with them |
| "make uninstall" | removes the installed binary |
| "make clean" | removes "bin/" |
| "make dev-image" | rebuilds the image of the development container from scratch |

Run "make lint" and "make test" before you report a change as done.

The development container has Go, tmux, fzf and golangci-lint. It has
no podman and no curb.
