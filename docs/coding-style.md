# Coding style

## Names

Use the Go naming style. Name things as the standard library does. If you
are not sure, look for a similar function there.

Do not invent words. A Go developer must understand a name without an
explanation.

| Do | Don't |
|---|---|
| "session, ok := sessions[id]" | "session, exists := sessions[id]" |
| "pane, found, err := s.FindPane(ctx, instanceID)" | "pane, isFound, err := ..." |
| "instanceID model.InstanceID" | "instance model.InstanceID" |
| "SessionByInstance" | "SessionOfInstance" |
| "eventFromLine" | "eventOfLine" |
| "current" | "holder" |
| "priority.Validate()" | "RecordedPriority(priority)" |
| "WriteRows(ctx, w, ...)" for a function that prints | "Rows(ctx, w, ...)" |
| "dir", "perm", "max" | "directory", "permissions", "maximum" |
