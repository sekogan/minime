package model

// Field names a field of a request or of a ticket from outside.
type Field int

const (
	FieldKey Field = iota + 1
	FieldDirectory
	FieldPrompt
	FieldTicketID
	FieldTitle
	FieldType
	FieldKind
	FieldPriority
	FieldCreatedAt
	FieldUpdatedAt
	// FieldTime is the time of the request itself.
	FieldTime
)

// Problem tells what is wrong with a field.
type Problem int

const (
	ProblemMissing Problem = iota + 1
	ProblemTooLong
	// ProblemEncoding means that the text is not valid UTF-8.
	ProblemEncoding
	// ProblemCharacter means that the text holds a forbidden character.
	ProblemCharacter
	// ProblemRelative means that the path is not absolute.
	ProblemRelative
	// ProblemUnknown means that the value is none of the known ones.
	ProblemUnknown
	// ProblemTime means that the time is too far in the future or before 1970.
	ProblemTime
)

// FieldError is the error for a bad field. It has the text of Err and wraps it.
type FieldError struct {
	Field   Field
	Problem Problem
	Err     error
}

func (e *FieldError) Error() string {
	return e.Err.Error()
}

func (e *FieldError) Unwrap() error {
	return e.Err
}
