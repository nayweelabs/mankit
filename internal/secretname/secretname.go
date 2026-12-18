// Package secretname is the rule for a name whose value is never shown, shared by settings and the diagnostics report until mankit's redact package holds it.
package secretname

import "regexp"

// Rule matches a flag, variable or setting name whose value is never shown, even when its key is not marked secret.
var Rule = regexp.MustCompile(`(?i)token|key|secret|pass|auth|credential|license`)
