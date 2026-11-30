package input

// Line is one physical input line, before or after input hooks. Command syntax
// may expand it into several sends, but Text cannot contain physical newlines.
// Mode stays unchanged when hooks rewrite Text.
type Line struct {
	Text string
	Mode SubmissionMode
}
