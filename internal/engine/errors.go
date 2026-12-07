package engine

type FlowError struct {
	Code       string
	Message    string
	Step       string
	Dependency string
	HTTPStatus int
	Attempts   int
	Cause      error
}

func (e *FlowError) Error() string {
	if e == nil {
		return "FLOW_INTERNAL_ERROR"
	}
	// Causes are intentionally excluded: transport, expression and provider
	// errors can contain URLs, request fragments or credential-bearing data.
	return e.Code + ": " + e.Message
}
func (e *FlowError) Unwrap() error { return e.Cause }

// ErrorCode exposes a stable diagnostic code without exposing the underlying cause.
func (e *FlowError) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}
