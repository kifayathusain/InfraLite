package proxy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	ErrUnavailable = errors.New("Caddy integration unavailable")
	ErrUnsafe      = errors.New("configuration outside the supported Caddyfile subset")
	ErrDrift       = errors.New("Caddy configuration changed")
	ErrInvalid     = errors.New("invalid route fields")
)

const maxFile = 256 << 10

type token struct {
	value            string
	start, end, line int
	quoted           bool
}
type block struct {
	addresses  []string
	body       []token
	start, end int
	source     string
	snippet    bool
}
type entry struct {
	words []token
	block *block
}

func lex(raw []byte) ([]token, error) {
	if bytes.IndexByte(raw, 0) >= 0 {
		return nil, ErrUnsafe
	}
	result := []token{}
	line := 0
	for i := 0; i < len(raw); {
		switch raw[i] {
		case '\n':
			line++
			i++
			continue
		case ' ', '\t', '\r':
			i++
			continue
		case '#':
			for i < len(raw) && raw[i] != '\n' {
				i++
			}
			continue
		}
		item := token{start: i, line: line}
		if raw[i] == '"' {
			item.quoted = true
			i++
			start := i
			for i < len(raw) && raw[i] != '"' && raw[i] != '\n' {
				if raw[i] == '\\' && i+1 < len(raw) {
					i++
				}
				i++
			}
			if i >= len(raw) || raw[i] != '"' {
				return nil, ErrUnsafe
			}
			item.value = string(raw[start:i])
			i++
		} else {
			start := i
			for i < len(raw) && !bytes.ContainsRune([]byte(" \t\r\n"), rune(raw[i])) {
				i++
			}
			item.value = string(raw[start:i])
		}
		item.end = i
		if strings.HasPrefix(item.value, "<<") {
			return nil, ErrUnsafe
		}
		result = append(result, item)
	}
	return result, nil
}
func brace(t token, v string) bool { return !t.quoted && t.value == v }
func parse(raw []byte, file string) ([]entry, error) {
	tokens, err := lex(raw)
	if err != nil {
		return nil, err
	}
	entries := []entry{}
	for i := 0; i < len(tokens); {
		first := tokens[i]
		start := i
		for i < len(tokens) && tokens[i].line == first.line && !brace(tokens[i], "{") && !brace(tokens[i], "}") {
			i++
		}
		words := tokens[start:i]
		if i == len(tokens) || !brace(tokens[i], "{") || tokens[i].line != first.line && len(words) != 0 {
			if len(words) == 0 {
				return nil, ErrUnsafe
			}
			entries = append(entries, entry{words: words})
			continue
		}
		i++
		depth := 1
		bodyStart := i
		for i < len(tokens) && depth > 0 {
			switch {
			case brace(tokens[i], "{"):
				depth++
			case brace(tokens[i], "}"):
				depth--
			}
			i++
		}
		if depth != 0 {
			return nil, ErrUnsafe
		}
		b := block{source: file, start: first.start, end: tokens[i-1].end, body: tokens[bodyStart : i-1]}
		for _, part := range words {
			for _, address := range strings.Split(part.value, ",") {
				if address != "" {
					b.addresses = append(b.addresses, address)
				}
			}
		}
		b.snippet = len(b.addresses) == 1 && strings.HasPrefix(b.addresses[0], "(") && strings.HasSuffix(b.addresses[0], ")")
		entries = append(entries, entry{words: words, block: &b})
	}
	return entries, nil
}

type snapshot struct {
	files     map[string][]byte
	blocks    []block
	imports   []string
	topImport bool
	root      string
}

var relative = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
var importGlob = regexp.MustCompile(`^[A-Za-z0-9_./*-]+$`)

func relPath(p string) bool {
	if !relative.MatchString(p) || path.Clean(p) != p || strings.HasPrefix(p, "/") || p == "." {
		return false
	}
	for _, piece := range strings.Split(p, "/") {
		if piece == ".." || strings.HasPrefix(piece, ".") {
			return false
		}
	}
	return true
}
func beneath(root, rel string) (string, error) {
	if !relPath(rel) {
		return "", ErrUnsafe
	}
	current := root
	for _, segment := range strings.Split(rel, "/") {
		current = filepath.Join(current, segment)
		stat, err := os.Lstat(current)
		if err != nil {
			return "", err
		}
		if stat.Mode()&os.ModeSymlink != 0 {
			return "", ErrUnsafe
		}
	}
	return current, nil
}
func readLocal(root, rel string) ([]byte, error) {
	p, err := beneath(root, rel)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, ErrUnsafe
	}
	value, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if len(value) > maxFile {
		return nil, ErrUnsafe
	}
	return value, err
}
func collect(root, main string) (snapshot, error) {
	s := snapshot{files: map[string][]byte{}, root: main}
	snippets := map[string]bool{}
	visiting := map[string]bool{}
	total := 0
	var visit func(string) error
	visit = func(file string) error {
		if visiting[file] || len(s.files) >= 64 {
			return ErrUnsafe
		}
		if _, ok := s.files[file]; ok {
			return ErrUnsafe
		}
		data, err := readLocal(root, file)
		if err != nil {
			return err
		}
		total += len(data)
		if total > 2<<20 {
			return ErrUnsafe
		}
		s.files[file] = data
		items, err := parse(data, file)
		if err != nil {
			return err
		}
		visiting[file] = true
		defer delete(visiting, file)
		for _, item := range items {
			if item.block != nil && item.block.snippet {
				name := strings.TrimSuffix(strings.TrimPrefix(item.block.addresses[0], "("), ")")
				snippets[name] = true
			}
		}
		handle := func(ts []token, top bool) error {
			for i, t := range ts {
				if t.quoted || t.value != "import" || i > 0 && ts[i-1].line == t.line && !brace(ts[i-1], "{") {
					continue
				}
				if i+1 >= len(ts) || ts[i+1].line != t.line {
					return ErrUnsafe
				}
				arg := ts[i+1].value
				if snippets[arg] {
					continue
				}
				if i+2 < len(ts) && ts[i+2].line == t.line && !brace(ts[i+2], "}") {
					return ErrUnsafe
				}
				if !importGlob.MatchString(arg) || strings.HasPrefix(arg, "/") || strings.Contains(path.Dir(arg), "*") {
					return ErrUnsafe
				}
				for _, part := range strings.Split(arg, "/") {
					if part == ".." || strings.HasPrefix(part, ".") {
						return ErrUnsafe
					}
				}
				pattern := path.Join(path.Dir(file), arg)
				if pattern == "sites-enabled/*.caddy" && top && file == main {
					if s.topImport {
						return ErrUnsafe
					}
					s.topImport = true
				}
				s.imports = append(s.imports, pattern)
				if !strings.Contains(pattern, "*") {
					if err := visit(pattern); err != nil {
						return err
					}
					continue
				}
				dir := path.Dir(pattern)
				base := root
				if dir != "." {
					var err error
					base, err = beneath(root, dir)
					if os.IsNotExist(err) {
						continue
					}
					if err != nil {
						return err
					}
				}
				entries, err := os.ReadDir(base)
				if err != nil {
					return err
				}
				for _, item := range entries {
					match, err := path.Match(path.Base(pattern), item.Name())
					if err != nil {
						return ErrUnsafe
					}
					if match && !strings.HasPrefix(item.Name(), ".") {
						if err = visit(path.Join(dir, item.Name())); err != nil {
							return err
						}
					}
				}
			}
			return nil
		}
		for _, item := range items {
			if item.block == nil {
				if len(item.words) == 0 || item.words[0].value != "import" {
					return ErrUnsafe
				}
				if err = handle(item.words, true); err != nil {
					return err
				}
				continue
			}
			s.blocks = append(s.blocks, *item.block)
			if err = handle(item.block.body, false); err != nil {
				return err
			}
		}
		return nil
	}
	err := visit(main)
	return s, err
}
func fingerprint(files map[string][]byte) string {
	keys := make([]string, 0, len(files))
	for name := range files {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	sum := sha256.New()
	for _, name := range keys {
		item := sha256.Sum256(files[name])
		sum.Write([]byte(name))
		sum.Write([]byte{0})
		sum.Write(item[:])
	}
	return hex.EncodeToString(sum.Sum(nil))
}
func sameJSON(a, b []byte) bool {
	var first, second any
	if json.Unmarshal(a, &first) != nil || json.Unmarshal(b, &second) != nil {
		return false
	}
	x, _ := json.Marshal(first)
	y, _ := json.Marshal(second)
	return bytes.Equal(x, y)
}
