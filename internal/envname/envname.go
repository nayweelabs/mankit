// Package envname is the one home of how an app's environment variable is named (G-STACK-20), in a package of its own so settings, which names a key's variable, and actor, which settings reaches through store, both use it.
package envname

import "strings"

// Name is the environment variable of key for the product id: NW_{PRODUCT}_{KEY}, both in capitals with '.' and '-' as '_', such as NW_DESIGNER_THEME.
func Name(id, key string) string {
	upper := strings.NewReplacer(".", "_", "-", "_")
	return "NW_" + strings.ToUpper(upper.Replace(id)) + "_" + strings.ToUpper(upper.Replace(key))
}
