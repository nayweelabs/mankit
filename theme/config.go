package theme

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/themenames"
	"go.naywee.com/mankit/v5/settings"
)

// Config is the colour part of an app's config.yaml:
//
//	theme: nord          # default, nord, gruvbox, solarized, high-contrast, mono
//	background: auto     # auto, dark or light: which variant of the theme
//
// Its fields, Theme and Background, and their yaml names are declared once in themenames.Colours (internal), whose shape Config is.
type Config themenames.Colours

// configPath is <config dir>/<app>/config.yaml.
func configPath(app string) (string, error) { return home.Config(app, "") }

// LoadConfig reads the colour settings from path, in either form of the file; a missing file is fine.
func LoadConfig(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := configdoc.Decode(b, &c); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Choice is a resolved theme: the shared styles and the colours an app
// builds its own from. Colors is empty when Mono is set.
type Choice struct {
	Base   Base
	Colors Colors
	Mono   bool
}

// Pick turns a theme name and a background (auto, dark, light or "") into
// a Choice; "" is each one's default, as settings gives it (Theme.Default,
// Background.Default). "light" is kept as the "default" theme
// (themenames.Default) on a light background.
func Pick(name, background string) (Choice, error) {
	if name == "" {
		name = settings.Theme.Default
	}
	if name == "light" {
		name, background = themenames.Default, "light"
	}
	if background == "" {
		background = settings.Background.Default
	}
	if name == "mono" {
		return Choice{Base: Mono, Mono: true}, nil
	}
	p, ok := PaletteNamed(name)
	if !ok {
		return Choice{}, fmt.Errorf("unknown theme %q (have: %s)", name, strings.Join(Names(), ", "))
	}
	dark := true
	switch background {
	case "auto":
		dark = darkTerminal()
	case "dark":
	case "light":
		dark = false
	default:
		return Choice{}, fmt.Errorf("unknown background %q (want auto, dark or light)", background)
	}
	c := p.Dark
	if !dark {
		c = p.Light
	}
	return Choice{Base: NewBase(p.Name, c, p.Light.Text), Colors: c}, nil
}

// darkTerminal asks the terminal for its background; tests replace it.
var darkTerminal = lipgloss.HasDarkBackground

// Resolve picks an app's theme: --theme when given, else mono under
// NO_COLOR, else theme and background as settings reads them, the variable
// NW_<APP>_THEME before the app's config.yaml, else default. flag is the
// --theme value, set whether it was given.
func Resolve(app, flag string, set bool) (Choice, error) {
	path, _ := configPath(app) // "" without a config dir
	return resolve(app, path, flag, set)
}

// ResolveIn is Resolve with the config.yaml at path, the app its folder names; "" reads no file.
func ResolveIn(path, flag string, set bool) (Choice, error) {
	return resolve(configdoc.IDOf(path), path, flag, set)
}

// resolve is Resolve for the app id with the config.yaml at path, read by settings, the one reader of a setting.
func resolve(id, path, flag string, set bool) (Choice, error) {
	rows, err := settings.LoadFor(id, path, []settings.Key{{Name: "theme"}, {Name: "background"}})
	if err != nil {
		return Choice{}, err
	}
	name, background := rows[0].Value, rows[1].Value
	switch {
	case set:
		return Pick(flag, background)
	case os.Getenv("NO_COLOR") != "":
		return Pick("mono", "")
	}
	return Pick(name, background)
}
