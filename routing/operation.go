package routing

import "fmt"

// Operation is a kind of call. What each kind needs is written in Needs and nowhere else: the model list,
// the choices of a page and the planner all ask it, so none can offer what another refuses.
type Operation string

// The operations, by the names that a client uses for them.
const (
	// OpAsk answers a prompt without tools, files or a session.
	OpAsk Operation = "ask"
	// OpJob is one job with tools in a sandbox.
	OpJob Operation = "jobs"
	// OpChat is a conversation: jobs that continue one session.
	OpChat Operation = "chat"
)

// Operations returns every operation.
func Operations() []Operation { return []Operation{OpAsk, OpJob, OpChat} }

// Needs returns what a login's CLI must have for o. A caller adds what the single call needs besides, such
// as Schema. An unknown operation is an error, never one without needs.
func (o Operation) Needs() (Features, error) {
	switch o {
	case OpAsk:
		return Features{Text: true}, nil
	case OpJob:
		// Without the event stream a CLI prints text that does not tell its answer from the rest.
		return Features{Agent: true, Stream: true}, nil
	case OpChat:
		return Features{Agent: true, Stream: true, Resume: true}, nil
	}
	return Features{}, Fail(KindInvalidRequest, fmt.Sprintf("the kind of call must be one of %v", Operations()))
}
