// Package mankitset says which answers a mankit set (serve's Contract.Mankit) gives, so every answer's ForMankit asks it the same way.
package mankitset

// HasV5 reports whether set gives mankit/v5's answers: v5, v6, which holds only ConfigList and gives every other answer as v5 does (contracts mankit/v6), and v7, which gives them with no field changed (contracts mankit/v7).
func HasV5(set string) bool { return set == "v5" || HasV6(set) }

// HasV6 reports whether set gives mankit/v6's ConfigList, each row with its group: v6, and v7, which keeps it as it is (contracts mankit/v7 config-list).
func HasV6(set string) bool { return set == "v6" || set == "v7" }

// HasV7 reports whether set gives mankit/v7's ConfigList, each row saying whether it is set by you (contracts mankit/v7 config-list): v7.
func HasV7(set string) bool { return set == "v7" }
