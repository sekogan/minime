# Coding style

## Names

Use the Go naming style. Name things as the standard library does. If you
are not sure, look for a similar function there.

Do not invent words. A Go developer must understand a name without an
explanation.

A variable with the path of a directory is "dir" or ends in "Dir". Any
other path is "path" or ends in "Path". This includes a path that can be
a file or a directory.

Separate the words of a file name with underscores.

| Do | Don't |
|---|---|
| "session, ok := sessions[id]" | "session, exists := sessions[id]" |
| "pane, found, err := s.FindPane(ctx, instanceID)" | "pane, isFound, err := ..." |
| "instanceID model.InstanceID" | "instance model.InstanceID" |
| "SessionsByTicket" | "SessionsOfTicket" |
| "eventFromLine" | "eventOfLine" |
| "current" | "holder" |
| "priority.Validate()" | "RecordedPriority(priority)" |
| "WriteRows(ctx, w, ...)" for a function that prints | "Rows(ctx, w, ...)" |
| "homeDir", "dataDir" for a directory | "home", "dataPath" |
| "socketPath", "logPath" for a file | "socket", "logFile" |
| "dir", "perm", "max" | "directory", "permissions", "maximum" |
| "unit_of_work.go" | "unitofwork.go" |
