package util

// Exception is a C++ exception (std::exception and its derived classes) thrown by ported code.
// Where the C++ code throws, the Go code panics with an *Exception; the handler framework
// (batch F) recovers it as drogon catches std::exception.
type Exception struct {
	// Type is the C++ class: "std::invalid_argument", "std::out_of_range",
	// "std::runtime_error"…
	Type string
	// What is the text of e.what().
	What string
}

func (e *Exception) Error() string { return e.Type + ": " + e.What }

// Throw panics with an *Exception, like `throw Type(what)`.
func Throw(typ, what string) {
	panic(&Exception{Type: typ, What: what})
}

// Exception classes used by the ported code.
const (
	InvalidArgument = "std::invalid_argument"
	OutOfRange      = "std::out_of_range"
	RuntimeError    = "std::runtime_error"
)
