// Package mankitset says which answers a mankit set (serve's Contract.Mankit) gives, so every answer's ForMankit asks it the same way.
package mankitset

// HasV5 reports whether set gives mankit/v5's answers: v5, and v6, which holds only ConfigList and gives every other answer as v5 does (contracts mankit/v6).
func HasV5(set string) bool { return set == "v5" || set == "v6" }
