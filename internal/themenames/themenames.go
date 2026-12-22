// Package themenames is the theme names, the one home of them, in a package of their own so settings, which offers them, and theme, which reads its colours through settings, both import it.
package themenames

// The theme names --theme and config.yaml accept.
const (
	Default      = "default"
	Nord         = "nord"
	Gruvbox      = "gruvbox"
	Solarized    = "solarized"
	HighContrast = "high-contrast"
	Mono         = "mono"
)

// Colours is the shape of the colour keys in config.yaml, the one home of it: theme.Config is it, and settings checks a change against it.
type Colours struct {
	Theme      string `yaml:"theme"`
	Background string `yaml:"background"`
}

// All is every theme name, default first and mono, which has no palette, last.
func All() []string { return []string{Default, Nord, Gruvbox, Solarized, HighContrast, Mono} }
