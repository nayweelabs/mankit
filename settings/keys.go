package settings

import (
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configdoc"
)

// An app that reads or writes keys of its own in config.yaml, such as e-designer's projects, finds them with KeysIn and writes the file in Form, so the file's form has one home (contracts mankit/v3 app-config).

// KeysIn is the mapping that holds the app's keys in root, config.yaml's top mapping as yaml.v3 parses it: spec in the Resource form, root itself in the bare form before it.
// A Resource whose spec is empty (null or "") gets a mapping there, which a writer fills; a spec that is neither is refused, naming its line, as no write may drop what it holds.
func KeysIn(root *yaml.Node) (*yaml.Node, error) { return configdoc.Writable(root) }

// ConfigForm makes version the version of the config form the app id reads and writes, naywee/<id>/config/v<version>, such as hubman's 2; an app that calls nothing stays on 1.
// The app calls it in an init, before anything reads its config; a version below 1, or a second call for id with another version, panics. A file in another form is then refused, naming the file and the form, and never rewritten: moving it is the app's own upgrade.
func ConfigForm(id string, version int) { configdoc.Use(id, version) }

// Form is b, the whole config.yaml an app is about to write at path (Path), in the Resource form of the app the path's folder names: a bare text, an empty one too, gets its keys under spec, and a Resource stays as it is.
// A Resource of another app's form is refused, and a text that would not read back as the same keys stays bare and is refused, saying why.
func Form(path string, b []byte) ([]byte, error) { return configdoc.Form(path, b) }
