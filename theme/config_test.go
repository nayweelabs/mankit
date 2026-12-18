package theme

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"slices"

	"go.naywee.com/mankit/v5/settings"

	"go.naywee.com/mankit/v5/internal/themenames"
)

func TestPick(t *testing.T) {
	darkTerminal = func() bool { return true }
	defer func() { darkTerminal = lipgloss.HasDarkBackground }()
	for _, c := range []struct {
		name, bg, wantName, wantText string
		mono                         bool
	}{
		{"", "", "default", DefaultPalette.Dark.Text, false},
		{"nord", "auto", "nord", Nord.Dark.Text, false},
		{"gruvbox", "light", "gruvbox", Gruvbox.Light.Text, false},
		{"solarized", "dark", "solarized", Solarized.Dark.Text, false},
		{"high-contrast", "", "high-contrast", HighContrast.Dark.Text, false},
		{"light", "", "default", DefaultPalette.Light.Text, false},
		{"mono", "", "mono", "", true},
	} {
		ch, err := Pick(c.name, c.bg)
		if err != nil || ch.Base.Name != c.wantName || ch.Colors.Text != c.wantText || ch.Mono != c.mono {
			t.Errorf("Pick(%q, %q) = %+v %v", c.name, c.bg, ch.Colors, err)
		}
	}
	if _, err := Pick("neon", ""); err == nil {
		t.Error("unknown theme accepted")
	}
	if _, err := Pick("nord", "sepia"); err == nil {
		t.Error("unknown background accepted")
	}
}

func TestEveryPaletteIsComplete(t *testing.T) {
	for _, p := range Palettes {
		for _, c := range []Colors{p.Dark, p.Light} {
			for _, v := range []string{c.Text, c.Accent, c.Dim, c.Border, c.Good, c.Warn, c.Bad, c.Info, c.Blue, c.Selection, c.Hit, c.CurHit} {
				if len(v) != 7 || v[0] != '#' {
					t.Errorf("%s: colour %q", p.Name, v)
				}
			}
		}
	}
}

func TestResolveOrder(t *testing.T) {
	darkTerminal = func() bool { return true }
	defer func() { darkTerminal = lipgloss.HasDarkBackground }()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("NO_COLOR", "")
	path, _ := configPath("app")
	if ch, _ := Resolve("app", "", false); ch.Base.Name != "default" {
		t.Fatalf("no config: %s", ch.Base.Name)
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte("theme: gruvbox\nbackground: light\nother: kept\n"), 0o644)
	if ch, _ := Resolve("app", "", false); ch.Base.Name != "gruvbox" || ch.Colors != Gruvbox.Light {
		t.Fatalf("config: %+v", ch.Base.Name)
	}
	if ch, _ := Resolve("app", "nord", true); ch.Base.Name != "nord" || ch.Colors != Nord.Light {
		t.Fatalf("--theme wins, background from config: %s", ch.Base.Name)
	}
	t.Setenv("NO_COLOR", "1")
	if ch, _ := Resolve("app", "", false); !ch.Mono {
		t.Fatal("NO_COLOR beats the config")
	}
	if ch, _ := Resolve("app", "nord", true); ch.Mono {
		t.Fatal("an explicit --theme beats NO_COLOR")
	}
	os.WriteFile(path, []byte("theme: [\n"), 0o644)
	if _, err := Resolve("app", "", false); err == nil {
		t.Fatal("broken config accepted")
	}
}

// G-STACK-19: NW_<APP>_THEME and NW_<APP>_BACKGROUND change the colours shop, an invented app, resolves, over its config.yaml; --theme and NO_COLOR keep their place above them.
func TestTheVariablesChangeTheColours(t *testing.T) {
	darkTerminal = func() bool { return true }
	defer func() { darkTerminal = lipgloss.HasDarkBackground }()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("NO_COLOR", "")
	path, _ := configPath("shop")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte("theme: gruvbox\nbackground: dark\n"), 0o644)
	t.Setenv("NW_SHOP_THEME", "nord")
	t.Setenv("NW_SHOP_BACKGROUND", "light")
	if ch, err := Resolve("shop", "", false); err != nil || ch.Base.Name != "nord" || ch.Colors != Nord.Light {
		t.Fatalf("the variables: %s %v", ch.Base.Name, err)
	}
	if ch, err := ResolveIn(path, "", false); err != nil || ch.Base.Name != "nord" {
		t.Fatalf("the variables, by path: %s %v", ch.Base.Name, err)
	}
	if ch, _ := Resolve("shop", "solarized", true); ch.Base.Name != "solarized" || ch.Colors != Solarized.Light {
		t.Fatalf("--theme wins, the background still the variable's: %s", ch.Base.Name)
	}
	t.Setenv("NO_COLOR", "1")
	if ch, _ := Resolve("shop", "", false); !ch.Mono {
		t.Fatal("NO_COLOR beats the variable")
	}
}

// The names theme offers are settings' theme key's values, both from one list, in its order.
func TestNamesAreTheSettingsValues(t *testing.T) {
	if got, want := Names(), settings.Theme.Values; !slices.Equal(got, want) {
		t.Fatalf("Names() = %v, settings offers %v", got, want)
	}
}

// The colour keys have one shape: LoadConfig reads both from either form of the file, and theme.Config is that shape (themenames.Colours).
func TestConfigIsTheOneColourShape(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shop")
	os.MkdirAll(dir, 0o755)
	for _, text := range []string{
		"theme: nord\nbackground: light\n",
		"apiVersion: naywee/shop/config/v1\nkind: Config\nmetadata:\n  id: shop\nspec:\n  theme: nord\n  background: light\n",
	} {
		path := filepath.Join(dir, "config.yaml")
		os.WriteFile(path, []byte(text), 0o644)
		if c, err := LoadConfig(path); err != nil || c != Config(themenames.Colours{Theme: "nord", Background: "light"}) {
			t.Errorf("LoadConfig(%q) = %+v, %v", text, c, err)
		}
	}
}
