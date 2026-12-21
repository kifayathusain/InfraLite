package proxy

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

type change struct {
	Name                string
	Before, After       []byte
	HadBefore, HasAfter bool
	Mode                uint32
}

func fileChanges(a, b map[string][]byte) []change {
	paths := map[string]bool{}
	for f := range a {
		paths[f] = true
	}
	for f := range b {
		paths[f] = true
	}
	names := make([]string, 0, len(paths))
	for f := range paths {
		names = append(names, f)
	}
	sort.Strings(names)
	out := []change{}
	for _, name := range names {
		before, had := a[name]
		after, has := b[name]
		if had != has || !bytes.Equal(before, after) {
			out = append(out, change{Name: name, Before: before, After: after, HadBefore: had, HasAfter: has, Mode: 0644})
		}
	}
	return out
}
func stages(root string, files map[string][]byte) (string, error) {
	temp, err := os.MkdirTemp(root, ".infralite-stage-")
	if err != nil {
		return "", err
	}
	abort := func(err error) (string, error) { _ = os.RemoveAll(temp); return "", err }
	if err = os.Chmod(temp, 0755); err != nil {
		return abort(err)
	}
	for name, data := range files {
		if !relPath(name) {
			return abort(ErrUnsafe)
		}
		file := filepath.Join(temp, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			return abort(err)
		}
		mode := os.FileMode(0644)
		if original, err := beneath(root, name); err == nil {
			if stat, err := os.Stat(original); err == nil {
				mode = stat.Mode().Perm()
			}
		}
		if err = os.WriteFile(file, data, mode); err != nil {
			return abort(err)
		}
	}
	return temp, nil
}
func writeAtomic(root, rel string, data []byte, mode os.FileMode) error {
	if !relPath(rel) {
		return ErrUnsafe
	}
	parent := root
	if dir := path.Dir(rel); dir != "." {
		if dir == "sites-enabled" {
			e := os.Mkdir(filepath.Join(root, dir), 0755)
			if e != nil && !os.IsExist(e) {
				return e
			}
		}
		var err error
		parent, err = beneath(root, dir)
		if err != nil {
			return err
		}
	}
	file := filepath.Join(parent, path.Base(rel))
	if info, err := os.Lstat(file); err == nil && !info.Mode().IsRegular() || err != nil && !os.IsNotExist(err) {
		return ErrUnsafe
	}
	f, err := os.CreateTemp(parent, ".infralite-write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), file); err != nil {
		return err
	}
	return syncDir(parent)
}
func syncDir(dir string) error {
	if filepath.Separator == '\\' {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func stateMatches(root, name string, want []byte, exists bool) bool {
	raw, err := readLocal(root, name)
	if !exists {
		return os.IsNotExist(err)
	}
	return err == nil && bytes.Equal(raw, want)
}
func applyFile(root string, c change, restore bool) error {
	before, had, after, has := c.Before, c.HadBefore, c.After, c.HasAfter
	if restore {
		before, had, after, has = after, has, before, had
	}
	if stateMatches(root, c.Name, after, has) {
		return nil
	}
	if !stateMatches(root, c.Name, before, had) {
		return ErrDrift
	}
	if has {
		return writeAtomic(root, c.Name, after, os.FileMode(c.Mode))
	}
	file, err := beneath(root, c.Name)
	if err != nil {
		return err
	}
	if err = os.Remove(file); err != nil {
		return err
	}
	return syncDir(filepath.Dir(file))
}
func fileMapEqual(a, b map[string][]byte) bool { return fingerprint(a) == fingerprint(b) }
func readJournalFile(file string) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 8<<20))
	if err != nil || len(data) >= 8<<20 {
		return nil, errors.Join(ErrUnsafe, err)
	}
	return data, nil
}
func safeStageName(p string) string {
	name := filepath.Base(p)
	if !strings.HasPrefix(name, ".infralite-stage-") {
		return ""
	}
	return name
}
