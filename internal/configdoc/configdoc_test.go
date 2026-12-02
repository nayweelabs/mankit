package configdoc

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestWrapPutsEveryLineUnderSpecAndReadsTheSameKeys(t *testing.T) {
	bare := "# my colours\ntheme: nord\n\nconfirm:\n  delete: name # always\ncommands:\n  - id: hi\n    label: say hi\n    run: |\n      echo hi\n      echo there\n"
	got, err := Wrap([]byte(bare), "example")
	if err != nil {
		t.Fatal(err)
	}
	want := "apiVersion: naywee/example/config/v1\nkind: Config\nmetadata:\n  id: example\nspec:\n  # my colours\n  theme: nord\n\n  confirm:\n    delete: name # always\n  commands:\n    - id: hi\n      label: say hi\n      run: |\n        echo hi\n        echo there\n"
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
	for _, bare := range []string{"", "\n", "# nothing yet\n"} {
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
