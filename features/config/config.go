// Package config keeps an app's feature switches in its config.yaml, as spec.features {off, on} (contracts mankit/v3 app-config says what each holds), so every app keeps them alike.
// It writes through the store (settings.Door.Edit), in the config folder's turn, keeping every other key, comment and the file's form, as every writer of config.yaml does.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/encode"
	"go.naywee.com/mankit/v5/settings"
)

// Key is the key of config.yaml that holds the switches; Off and On are its lists.
const (
	Key = "features"
	Off = "off"
	On  = "on"
)

// Store is the features.Store of the app whose config.yaml is at path (settings.Path), for the features of all: Off reads features.off, On features.on,
// and Keep keeps a switch in the list it belongs to. A feature that waits for the owner's on (Feature.WaitsForOn) is kept only in features.on while switched on and in neither list once off;
// any other is kept in features.off while off and in neither list once on. A missing file, key or list switches nothing; a switch that changes nothing writes nothing.
// Each func reads or writes the file when called, so the store is safe for concurrent use; path "" is settings.ErrNoConfigDir on every call.
func Store(path string, all []features.Feature) features.Store {
	return DoorStore(settings.Door{Path: func() string { return path }}, all)
}

// DoorStore is Store over the app's config door, whose Path is found at each call: Keep writes through the door's Edit, so a switch that leaves a file the door's Schema or Check refuses is refused, type refused, and nothing is written.
func DoorStore(d settings.Door, all []features.Feature) features.Store {
	waits := func(id string) bool {
		return slices.ContainsFunc(all, func(f features.Feature) bool { return f.ID == id && f.WaitsForOn() })
	}
	path := func() string {
		if d.Path == nil {
			return ""
		}
		return d.Path()
	}
	return features.Store{
		Off:  func() ([]string, error) { return ids(path(), Off) },
		On:   func() ([]string, error) { return ids(path(), On) },
		Keep: func(id string, off bool) error { return keep(d, path(), id, off && !waits(id), !off && waits(id)) },
	}
}

// ids is the feature ids features.<list> holds in the file at path, in its order.
func ids(path, list string) ([]string, error) {
	if path == "" {
		return nil, settings.ErrNoConfigDir
	}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	doc, err := configdoc.Parse(path, b)
	if err != nil {
		return nil, err
	}
	if err := configdoc.CheckSpec(doc.Content[0]); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	seq, err := listIn(path, configdoc.Keys(doc.Content[0]), list, false)
	if err != nil || seq == nil {
		return []string{}, err
	}
	out := make([]string, 0, len(seq.Content))
	for _, n := range seq.Content {
		out = append(out, n.Value)
	}
	return out, nil
}

// keep puts id in features.off when inOff says so and takes it out otherwise, and the same for features.on, in one edit of the file at path, d's config, through d's Edit;
// a list left empty is removed, and features too once both are.
func keep(d settings.Door, path, id string, inOff, inOn bool) error {
	if path == "" {
		return settings.ErrNoConfigDir
	}
	d.Path = func() string { return path }
	// Read, changed and written in the file's turn, so a change made meanwhile is never lost (ADR-S22).
	return d.Edit(func(old []byte, _ bool) ([]byte, error) {
		start := old
		if len(bytes.TrimSpace(old)) == 0 && (inOff || inOn) {
			var err error
			if start, err = configdoc.Form(path, old); err != nil { // a new file is a Resource
				return nil, err
			}
		}
		doc, err := configdoc.Parse(path, start)
		if err != nil {
			return nil, err
		}
		resource := configdoc.IsResource(doc.Content[0])
		root, err := configdoc.Writable(doc.Content[0])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		changed := false
		for _, l := range []struct {
			name string
			in   bool
		}{{Off, inOff}, {On, inOn}} {
			seq, err := listIn(path, root, l.name, l.in)
			if err != nil {
				return nil, err
			}
			if seq == nil {
				continue
			}
			is := func(n *yaml.Node) bool { return n.Value == id }
			switch at := slices.IndexFunc(seq.Content, is); {
			case l.in && at < 0:
				seq.Content = append(seq.Content, configdoc.Scalar(id))
				changed = true
			case !l.in && at >= 0:
				seq.Content = slices.DeleteFunc(seq.Content, is) // every copy, so a hand-written duplicate does not keep it
				changed = true
			}
			if len(seq.Content) == 0 {
				drop(root, l.name)
				changed = true
			}
		}
		if !changed {
			return old, nil
		}
		if len(root.Content) == 0 && !resource {
			return []byte{}, nil
		}
		return encode.YAML(doc)
	})
}

// listIn is the list features.<name> among keys, made (with features) when create is set and it is missing; nil when it is missing and not made.
// A features that is not a mapping, a list that is not a list of ids, is refused naming its line.
func listIn(path string, keys *yaml.Node, name string, create bool) (*yaml.Node, error) {
	if keys == nil {
		return nil, nil
	}
	fs := configdoc.Lookup(keys, Key)
	missing := fs == nil || fs.Tag == "!!null"
	switch {
	case missing && !create:
		return nil, nil
	case fs == nil:
		fs = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		keys.Content = append(keys.Content, configdoc.Scalar(Key), fs)
	case missing:
		*fs = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	case fs.Kind != yaml.MappingNode:
		return nil, fmt.Errorf("%s: line %d: %s is not a map of %s and %s", path, fs.Line, Key, Off, On)
	}
	seq := configdoc.Lookup(fs, name)
	missing = seq == nil || seq.Tag == "!!null"
	switch {
	case missing && !create:
		return nil, nil
	case seq == nil:
		seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		fs.Content = append(fs.Content, configdoc.Scalar(name), seq)
	case missing:
		*seq = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	case seq.Kind != yaml.SequenceNode:
		return nil, fmt.Errorf("%s: line %d: %s.%s is not a list of feature ids", path, seq.Line, Key, name)
	}
	for _, n := range seq.Content {
		if n.Kind != yaml.ScalarNode || n.Value == "" {
			return nil, fmt.Errorf("%s: line %d: %s.%s is not a list of feature ids", path, n.Line, Key, name)
		}
	}
	return seq, nil
}

// drop removes features.<name> from keys, and features once it holds nothing.
func drop(keys *yaml.Node, name string) {
	fs := configdoc.Lookup(keys, Key)
	if i := configdoc.KeyAt(fs, name); i >= 0 {
		fs.Content = slices.Delete(fs.Content, i, i+2)
	}
	if len(fs.Content) == 0 {
		i := configdoc.KeyAt(keys, Key)
		keys.Content = slices.Delete(keys.Content, i, i+2)
	}
}

// Check refuses text, a whole config.yaml about to be written at path, in either form, where its features key is not one Store would keep for the features of all, the app's with mankit's own (features.WithBuiltIn): a list of the wrong shape, a feature all does not hold,
// or a feature in the list it does not belong in (one that waits for the owner's on belongs in features.on, any other in features.off), naming the line. A lockable feature (pro or enterprise) in features.on changes nothing and is taken, not refused:
// a lockable feature starts on once unlocked (ADR-E9), and a config written before kept a switched-on one there.
func Check(path string, text []byte, all []features.Feature) error {
	doc, err := configdoc.Parse(path, text)
	if err != nil {
		return err
	}
	if err := configdoc.CheckSpec(doc.Content[0]); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	keys := configdoc.Keys(doc.Content[0])
	// Widened only when all lacks mankit's own, so a list already widened (a List's) does not name mcp twice in a refusal.
	if !slices.ContainsFunc(all, func(f features.Feature) bool { return f.ID == features.MCP.ID }) {
		all = features.WithBuiltIn(all)
	}
	for _, l := range []struct {
		name string
		on   bool
	}{{Off, false}, {On, true}} {
		seq, err := listIn(path, keys, l.name, false)
		if err != nil || seq == nil {
			if err != nil {
				return err
			}
			continue
		}
		for _, n := range seq.Content {
			at := slices.IndexFunc(all, func(f features.Feature) bool { return f.ID == n.Value })
			if at < 0 {
				ids := make([]string, len(all))
				for i, f := range all {
					ids[i] = f.ID
				}
				return fmt.Errorf("%s: line %d: %s.%s: unknown feature %q; the features are %s", path, n.Line, Key, l.name, n.Value, strings.Join(ids, ", "))
			}
			f := all[at]
			if l.on && f.Lockable() {
				continue
			}
			if f.WaitsForOn() != l.on {
				belongs := map[bool]string{true: On, false: Off}[f.WaitsForOn()]
				return fmt.Errorf("%s: line %d: %s.%s lists %s, which belongs in %s.%s", path, n.Line, Key, l.name, n.Value, Key, belongs)
			}
		}
	}
	return nil
}
