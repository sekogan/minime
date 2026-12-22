# minime

minime helps one user work with many Claude Code sessions at once.
Its CLI is "mm". "mm" is a thin layer over tmux, fzf, curb and Claude
Code hooks. One static binary runs on the host and, mounted read-only,
in every container.

## Layout

| Path | Content |
|---|---|
| "cmd/mm" | the program entry. It calls "cli" and nothing else. |
| "cmd/mm-import" | the program that imports the JSON files into the database |
| "internal/model" | sessions, tickets, states and their rules |
| "internal/jsonstore" | the JSON files of the model and the lock |
| "internal/store" | the SQLite database of the model |
| "internal/bridge" | the log between a container and the host |
| "internal/track" | brings the model up to date from the logs and tmux |
| "internal/launch" | starts and resumes an instance |
| "internal/picker" | rows, order, preview and the accept decision |
| "internal/tmux" | tmux adapter |
| "internal/fzf" | fzf adapter |
| "internal/jira" | Jira client |
| "internal/dirs" | finds directories in the file system |
| "internal/cli" | the command table, the settings, the wiring of all parts |
| "plugin" | the Claude Code plugin, embedded into "mm" |
| "docs" | documents about the architecture |
| "curb.yaml" | the curb configuration |
| "Containerfile" | the image of the development container |

## Allowed imports

| Package | May import, besides the standard library |
|---|---|
| "model" | nothing |
| "jsonstore", "bridge", "track", "launch", "picker" | "model" |
| "store" | "model", "modernc.org/sqlite" |
| "tmux", "fzf", "jira" | "model" |
| "dirs" | nothing |
| "plugin" | nothing |
| "cli" | every package above except "jsonstore", "go.yaml.in/yaml/v3" |
| "cmd/mm" | "cli" |
| "cmd/mm-import" | "model", "store", "jsonstore" |

Tests may also import testify.

## Rules for the code

- "model" does no I/O and no formatting. Every change of the model is a
  method of "model".
- "track", "launch" and "picker" are the application layer. They run
  no program, open no file and read no environment variable.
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
- No test needs podman, curb or a container.

## Docs

"docs/architecture.md" holds only rules that bind more than one
package. A rule that one package can change alone is an implementation
detail of that package.

## Privacy

- No tracked file and no commit names a company, its products, its
  projects or its Jira keys.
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
| "make uninstall" | removes the installed binary |
| "make clean" | removes "bin/" |
| "make dev-image" | rebuilds the image of the development container from scratch |

Run "make lint" and "make test" before you report a change as done.

The development container has Go, tmux, fzf and golangci-lint. It has
no podman and no curb.
