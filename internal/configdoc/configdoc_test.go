package configdoc

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Wrap puts the keys and the comments yaml.v3 keeps on them under spec; a blank line between keys, which yaml.v3 does not keep, goes.
func TestWrapPutsTheKeysUnderSpecAndReadsTheSameKeys(t *testing.T) {
	bare := "# my colours\ntheme: nord\n\nconfirm:\n  delete: name # always\ncommands:\n  - id: hi\n    label: say hi\n    run: |\n      echo hi\n      echo there\n"
	got, err := Wrap([]byte(bare), "example")
	if err != nil {
		t.Fatal(err)
	}
	want := "apiVersion: naywee/example/config/v1\nkind: Config\nmetadata:\n  id: example\nspec:\n  # my colours\n  theme: nord\n  confirm:\n    delete: name # always\n  commands:\n    - id: hi\n      label: say hi\n      run: |\n        echo hi\n        echo there\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	var before, after map[string]any
	if err := yaml.Unmarshal([]byte(bare), &before); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(got, &after); err != nil {
		t.Fatal(err)
	}
	if yb, _ := yaml.Marshal(before); string(yb) != string(must(yaml.Marshal(Map(after)))) {
		t.Fatalf("the keys changed:\n%s", got)
	}
	if again, err := Wrap(got, "example"); err != nil || string(again) != string(got) {
		t.Fatalf("a Resource was wrapped again: %v\n%s", err, again)
	}
}

func TestWrapOfAnEmptyFileIsAnEmptySpec(t *testing.T) {
	for _, bare := range []string{"", "\n"} {
		got, err := Wrap([]byte(bare), "example")
		if err != nil {
			t.Fatal(err)
		}
		var c struct{ Theme string }
		if err := Decode(got, &c); err != nil || c.Theme != "" {
			t.Fatalf("%q: %v\n%s", bare, err, got)
		}
	}
}

func TestDecodeReadsBothForms(t *testing.T) {
	for _, text := range []string{"theme: nord\n", "apiVersion: naywee/x/config/v1\nkind: Config\nmetadata:\n  id: x\nspec:\n  theme: nord\n"} {
		var c struct{ Theme string }
		if err := Decode([]byte(text), &c); err != nil || c.Theme != "nord" {
			t.Fatalf("%q: %+v %v", text, c, err)
		}
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// Probes: a document end marker, a --- inside a block scalar and comments wrap and read back the same; a second document never wraps.
func TestWrapProbes(t *testing.T) {
	for name, bare := range map[string]string{
		"a document end marker":         "theme: nord\n...\n",
		"--- inside a block scalar":     "commands:\n  - id: sep\n    label: a line\n    run: |\n      echo one\n      ---\n      echo two\n",
		"comments everywhere":           "# head\ntheme: nord # line\n# before background\nbackground: dark\n# foot\n",
		"a document start marker alone": "---\ntheme: nord\n",
	} {
		got, err := Wrap([]byte(bare), "example")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var before, after map[string]any
		_ = yaml.Unmarshal([]byte(bare), &before)
		if err := yaml.Unmarshal(got, &after); err != nil || string(must(yaml.Marshal(before))) != string(must(yaml.Marshal(Map(after)))) {
			t.Errorf("%s: does not read back the same (%v):\n%s", name, err, got)
		}
	}
	got, err := Wrap([]byte("# c\ntheme: nord # line\n"), "example")
	if err != nil || !strings.Contains(string(got), "# c") || !strings.Contains(string(got), "theme: nord # line") {
		t.Errorf("comments lost: %v\n%s", err, got)
	}
	if _, err := Wrap([]byte("theme: nord\n---\ntheme: gruvbox\n"), "example"); err == nil || !strings.Contains(err.Error(), "more than one YAML document") {
		t.Errorf("a second document: %v", err)
	}
}

// Form refuses a Resource of another app's form.
func TestFormRefusesAnotherAppsResource(t *testing.T) {
	path := "/home/ada/.config/naywee/example/config.yaml"
	for _, text := range []string{
		"apiVersion: naywee/kanban/config/v1\nkind: Config\nmetadata:\n  id: example\nspec: {}\n",
		"apiVersion: naywee/example/config/v1\nkind: Layout\nmetadata:\n  id: example\nspec: {}\n",
		"apiVersion: naywee/example/config/v1\nkind: Config\nmetadata:\n  id: kanban\nspec: {}\n",
	} {
		if _, err := Form(path, []byte(text)); err == nil {
			t.Errorf("taken:\n%s", text)
		}
	}
	if _, err := Form(path, []byte("apiVersion: naywee/example/config/v1\nkind: Config\nmetadata:\n  id: example\nspec: {}\n")); err != nil {
		t.Errorf("its own: %v", err)
	}
}

// KeysText keeps each key on the line the file has it, so a strict reader names the user's line.
func TestKeysTextKeepsTheLines(t *testing.T) {
	text := "apiVersion: naywee/x/config/v1\nkind: Config\nmetadata:\n  id: x\nspec:\n  theme: nord\n  commands:\n    - id: a\n      bogus: 1\n"
	got, err := KeysText([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(got), "\n")
	if lines[5] != "theme: nord" || lines[8] != "    bogus: 1" {
		t.Fatalf("lines moved:\n%q", got)
	}
}

// A file of comments and no key stays bare, so no comment is dropped; once a key is written, the next move wraps it with its comments.
func TestACommentOnlyFileStaysBare(t *testing.T) {
	bare := "# my settings go here\n# theme: nord\n"
	got, err := Wrap([]byte(bare), "example")
	if err != nil || string(got) != bare {
		t.Fatalf("%v:\n%s", err, got)
	}
	withKey := bare + "background: dark\n"
	got, err = Wrap([]byte(withKey), "example")
	if err != nil || !strings.Contains(string(got), "# my settings go here") || !strings.Contains(string(got), "# theme: nord") || !strings.HasPrefix(string(got), "apiVersion: naywee/example/config/v1\n") {
		t.Fatalf("with a key: %v\n%s", err, got)
	}
}

// Writable gives an empty spec (null or "") a mapping, and refuses any other spec that is not a mapping, naming its line, so no write drops what it holds.
func TestWritableTakesAnEmptySpecAndRefusesAnyOther(t *testing.T) {
	head := "apiVersion: naywee/example/config/v1\nkind: Config\nmetadata:\n  id: example\n"
	for spec, refused := range map[string]bool{"spec:\n": false, "spec: ''\n": false, "spec: {}\n": false, "spec: [theme]\n": true, "spec: dark\n": true} {
		doc, err := Parse("config.yaml", []byte(head+spec))
		if err != nil {
			t.Fatal(err)
		}
		keys, err := Writable(doc.Content[0])
		switch {
		case refused && (err == nil || !strings.Contains(err.Error(), "line 5")):
			t.Errorf("%q: Writable = %v, want a refusal naming line 5", spec, err)
		case !refused && (err != nil || keys == nil || keys.Kind != yaml.MappingNode):
			t.Errorf("%q: Writable = %v, %v; want a mapping", spec, keys, err)
		}
		if err := CheckSpec(doc.Content[0]); (err != nil) != refused {
			t.Errorf("%q: CheckSpec = %v", spec, err)
		}
	}
}

// A key left out, or written null (~, null) or empty, is unset; any other value, a "null" in quotes, a zero or a list among them, sets the key.
func TestUnsetIsAMissingNullOrEmptyValue(t *testing.T) {
	for text, unset := range map[string]bool{
		"other: 1\n": true, "theme:\n": true, "theme: ~\n": true, "theme: null\n": true, "theme: ''\n": true,
		"theme: \"null\"\n": false, "theme: 0\n": false, "theme: dark\n": false, "theme: [dark]\n": false, "theme: {}\n": false,
	} {
		doc, err := Parse("config.yaml", []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if got := Unset(Lookup(doc.Content[0], "theme")); got != unset {
			t.Errorf("%q: Unset = %v, want %v", text, got, unset)
		}
	}
}
