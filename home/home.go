// Package home is where the org's apps keep their files: one config folder, one data folder and one logs folder for the org, and a folder per product in each.
// It names paths and writes nothing itself; the first ask for an app's folders runs the move of its old ones that store sets (MoveWith).
package home

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"go.naywee.com/mankit/v5/build"
)

// Org is the name of the org's folders, written only here so a rename changes one line.
const Org = "naywee"

// OldOrg is the name the org's folders had up to mankit v4; Moves names an app's folders under it, for the app to move them once.
const OldOrg = "elderlygate"

// ReleasedForms is the old org word that starts the forms contracts released before naywee, such as mankit's server, store and queue files; contracts names those forms, so each keeps it until its next version (CT-RULE-1), never following the folders (ADR-S15).
// A new form starts with naywee, written where it is named; an app's answers start with the Org of their serve.Contract.
const ReleasedForms = "elderlygate"

// Dir is the config folder: $XDG_CONFIG_HOME/<Org>, else ~/.config/<Org>, the same on Linux and macOS.
func Dir() (string, error) { return config(Org) }

// Data is the data folder: $XDG_DATA_HOME/<Org>, else ~/.local/share/<Org>, the same on Linux and macOS.
func Data() (string, error) { return data(Org) }

// Logs is the logs folder (G-STACK-8): $XDG_STATE_HOME/<Org>, else ~/.local/state/<Org> on Linux, and ~/Library/Logs/<Org> on macOS.
func Logs() (string, error) { return logs(Org) }

func config(org string) (string, error) { return base("XDG_CONFIG_HOME", ".config", org) }

func data(org string) (string, error) {
	return base("XDG_DATA_HOME", filepath.Join(".local", "share"), org)
}

func logs(org string) (string, error) {
	if runtime.GOOS == "darwin" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(h, "Library", "Logs", org), nil
	}
	return base("XDG_STATE_HOME", filepath.Join(".local", "state"), org)
}

// ProductLogs is <Logs>/<id>, the logs folder of the product with that ID.
func ProductLogs(id string) (string, error) {
	moveOnce(id)
	return under(Logs, id)
}

// dev ends the name of a dev build's own folders (ADR-L5).
const dev = "-dev"

// Folder is the name of the product id's config and data folders: id in a release, <id>-dev in every other build (build.Released), so a dev build never reads or writes a release's (ADR-L5).
func Folder(id string) string {
	if build.Released() {
		return id
	}
	return id + dev
}

// OrgDir is the folder of the org's own files, the org license and its queue: Dir in a release, <Org>-dev beside it in every other build, so a dev build never reads or writes a release's org license (ADR-L5). Products stay under Dir, in Folder(id).
func OrgDir() (string, error) { return orgDir(Org) }

func orgDir(org string) (string, error) {
	dir, err := config(org)
	if err != nil || build.Released() {
		return dir, err
	}
	return dir + dev, nil
}

// ID is the product ID whose folder is named folder, the reverse of Folder.
func ID(folder string) string {
	if build.Released() {
		return folder
	}
	return strings.TrimSuffix(folder, dev)
}

// Product is <Dir>/<Folder(id)>, the config folder of the product with that ID.
func Product(id string) (string, error) {
	moveOnce(id)
	return under(Dir, Folder(id))
}

// ProductData is <Data>/<Folder(id)>, the data folder of the product with that ID.
func ProductData(id string) (string, error) {
	moveOnce(id)
	return under(Data, Folder(id))
}

// ProductDataAsIs is ProductData without the move of the app's old folders, for the store's own files while a move runs, such as a copy's journal or a database adapter's file.
func ProductDataAsIs(id string) (string, error) { return under(Data, Folder(id)) }

// File is <Product(id)>/<name>; it only names the path and never touches a file (Migrate copies the old ones).
func File(id, name string) (string, error) {
	dir, err := Product(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// Config is <dir>/<Folder(id)>/config.yaml, the one file of each app a person edits; an empty dir is File(id, "config.yaml"). It only names the path.
func Config(id, dir string) (string, error) {
	if dir == "" {
		return File(id, "config.yaml")
	}
	return filepath.Join(dir, Folder(id), "config.yaml"), nil
}

// Current is the file to read id's name from now: File(id, name), or the old file in the system's config folder, read in place,
// while File is missing, store.Migrate has not copied it and the old one exists. It never touches a file.
func Current(id, name string) (string, error) {
	to, err := File(id, name)
	if err != nil || exists(to) {
		return to, err
	}
	mark, err := MigratedMark(id, name)
	if err != nil || exists(mark) {
		return to, err
	}
	if old, err := os.UserConfigDir(); err == nil && exists(filepath.Join(old, id, name)) {
		return filepath.Join(old, id, name), nil
	}
	return to, nil
}

// Move is one folder of an app under OldOrg and its place under Org.
type Move struct{ From, To string }

// renamed is each app's folder name under OldOrg where it is not its product ID (Renamed).
var (
	renamedMu sync.Mutex
	renamed   = map[string]string{}
)

// Renamed says the app whose product ID is id kept its folders under OldOrg as old, such as designer's e-designer, so Moves takes them from there; an app whose old folders are named after its ID calls nothing.
// The app calls it in an init, before anything asks for its folders, as the first ask moves them.
func Renamed(id, old string) {
	renamedMu.Lock()
	defer renamedMu.Unlock()
	renamed[id] = old
}

// OldFolder is the name of id's folders under OldOrg: its Renamed name, else id.
func OldFolder(id string) string {
	renamedMu.Lock()
	defer renamedMu.Unlock()
	if old, ok := renamed[id]; ok {
		return old
	}
	return id
}

// Moves are the folders the app id kept under OldOrg, named OldFolder(id), each with its place under Org, named id:
// its config folder, its data folder, its logs folder and its marks of files store.Migrate copied. It only names the paths, whether they exist or not.
func Moves(id string) ([]Move, error) {
	old := OldFolder(id)
	var out []Move
	for _, place := range []struct {
		root     func(org string) (string, error)
		from, to string
	}{
		{config, Folder(old), Folder(id)},
		{data, Folder(old), Folder(id)},
		{logs, Folder(old), Folder(id)},
		{config, filepath.Join(".migrated", Folder(old)), filepath.Join(".migrated", Folder(id))},
	} {
		from, err := place.root(OldOrg)
		if err != nil {
			return nil, err
		}
		to, err := place.root(Org)
		if err != nil {
			return nil, err
		}
		out = append(out, Move{From: filepath.Join(from, place.from), To: filepath.Join(to, place.to)})
	}
	return out, nil
}

// The move of an app's old folders (Moves), run by itself the first time anything asks for the app's config, data or logs folder: once per id in a process, by the mover store sets (store.MoveOld), so no app has to call it.
// Another ask for the same app while the move runs waits for it; the move itself asks only through ProductDataAsIs, so it never waits for itself.
var (
	mover    func(id string)
	moveMu   sync.Mutex
	moveDone = map[string]*sync.Once{}
)

// MoveWith makes move the mover of an app's old folders; store sets it to store.MoveOld when it is linked in, and nothing else does.
func MoveWith(move func(id string)) { mover = move }

// moveOnce runs the mover for id the first time its folders are asked for in this process.
func moveOnce(id string) {
	if mover == nil {
		return
	}
	moveMu.Lock()
	once := moveDone[id]
	if once == nil {
		once = new(sync.Once)
		moveDone[id] = once
	}
	moveMu.Unlock()
	once.Do(func() { mover(id) })
}

// OldOrgDir is OrgDir under OldOrg: the folder of the org's own files, the org licenses among them, up to mankit v4.
func OldOrgDir() (string, error) { return orgDir(OldOrg) }

// MigratedMark is the mark store.Migrate leaves once it copied id's old name, one per Folder(id), so a dev build's copy never stops a release's: Current reads the old file in place only while it is missing.
func MigratedMark(id, name string) (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".migrated", Folder(id), name), nil
}

// exists reports whether something is at path.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// base is $env/<org> when env holds an absolute path, else ~/<fallback>/<org>.
func base(env, fallback, org string) (string, error) {
	dir := os.Getenv(env)
	if !filepath.IsAbs(dir) {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(h, fallback)
	}
	return filepath.Join(dir, org), nil
}

// under is name inside the folder root returns.
func under(root func() (string, error), name string) (string, error) {
	dir, err := root()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}
