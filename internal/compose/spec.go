package compose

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
	"strconv"
	"strings"

	"github.com/kifayathusain/InfraLite/internal/applications"
	"github.com/kifayathusain/InfraLite/internal/registry"
	"gopkg.in/yaml.v3"
)

var (
	ErrInvalid     = errors.New("invalid or unsupported Compose configuration")
	ErrDrift       = errors.New("Compose project has drifted")
	ErrUnavailable = errors.New("Compose v2 unavailable")
	ErrNotFound    = errors.New("project not found")
	validName      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	validVariable  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

type spec struct {
	Name     string                 `yaml:"name,omitempty" json:"-"`
	Version  string                 `yaml:"version,omitempty" json:"-"`
	Services map[string]serviceSpec `yaml:"services" json:"services"`
	Volumes  map[string]volumeSpec  `yaml:"volumes,omitempty" json:"volumes,omitempty"`
	Networks map[string]networkSpec `yaml:"networks,omitempty" json:"networks,omitempty"`
}
type serviceSpec struct {
	Image       string            `yaml:"image" json:"image"`
	Command     []string          `yaml:"command,omitempty" json:"command,omitempty"`
	Restart     string            `yaml:"restart,omitempty" json:"restart,omitempty"`
	Environment map[string]string `yaml:"environment,omitempty" json:"environment,omitempty"`
	EnvFile     []string          `yaml:"env_file,omitempty" json:"-"`
	Ports       []string          `yaml:"ports,omitempty" json:"ports,omitempty"`
	Volumes     []string          `yaml:"volumes,omitempty" json:"volumes,omitempty"`
	Networks    []string          `yaml:"networks,omitempty" json:"networks,omitempty"`
	DependsOn   []string          `yaml:"depends_on,omitempty" json:"depends_on,omitempty"`
}
type volumeSpec struct {
	Driver string `yaml:"driver,omitempty" json:"driver,omitempty"`
}
type networkSpec struct {
	Driver   string `yaml:"driver,omitempty" json:"driver,omitempty"`
	Internal bool   `yaml:"internal,omitempty" json:"internal,omitempty"`
}
type ServiceView struct {
	Name            string   `json:"name"`
	Image           string   `json:"image"`
	Ports           []string `json:"ports,omitempty"`
	Volumes         []string `json:"volumes,omitempty"`
	Networks        []string `json:"networks,omitempty"`
	EnvironmentKeys []string `json:"environmentKeys,omitempty"`
}

func under(root, file string) (string, error) {
	if file == "" || filepath.IsAbs(file) || filepath.VolumeName(file) != "" {
		return "", ErrInvalid
	}
	p, err := filepath.EvalSymlinks(filepath.Join(root, file))
	if err != nil {
		return "", ErrInvalid
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", ErrInvalid
	}
	return p, nil
}
func readFile(p string) ([]byte, error) {
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, ErrInvalid
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, ErrInvalid
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	if err != nil || len(data) > 64<<10 {
		return nil, ErrInvalid
	}
	return data, nil
}
func parse(name, dir string, raw []byte) (spec, string, error) {
	var body spec
	if !validName.MatchString(name) || len(raw) > 64<<10 {
		return body, "", ErrInvalid
	}
	// A strict subset avoids interpreting unsupported Compose features before validation.
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&body); err != nil {
		return body, "", ErrInvalid
	}
	var more any
	if decoder.Decode(&more) != io.EOF || body.Name != "" && body.Name != name || len(body.Services) == 0 || len(body.Services) > 32 || len(body.Volumes) > 32 || len(body.Networks) > 16 {
		return body, "", ErrInvalid
	}
	for name, v := range body.Volumes {
		if !validName.MatchString(name) || v.Driver != "" && v.Driver != "local" {
			return body, "", ErrInvalid
		}
	}
	for name, v := range body.Networks {
		if !validName.MatchString(name) || v.Driver != "" && v.Driver != "bridge" {
			return body, "", ErrInvalid
		}
	}
	for service, s := range body.Services {
		if !validName.MatchString(service) || len(s.Environment) > 100 || len(s.EnvFile) > 8 || len(s.Ports) > 16 || len(s.Volumes) > 16 || len(s.Command) > 64 {
			return body, "", ErrInvalid
		}
		if _, err := registry.ParseImage(s.Image); err != nil {
			return body, "", ErrInvalid
		}
		if s.Restart != "" && s.Restart != "no" && s.Restart != "unless-stopped" && s.Restart != "always" && s.Restart != "on-failure" {
			return body, "", ErrInvalid
		}
		for _, p := range s.Ports {
			if !validPort(p) {
				return body, "", ErrInvalid
			}
		}
		for _, v := range s.Volumes {
			if !validVolume(v, body.Volumes) {
				return body, "", ErrInvalid
			}
		}
		for _, n := range s.Networks {
			if n != "default" {
				if _, ok := body.Networks[n]; !ok {
					return body, "", ErrInvalid
				}
			}
		}
		for _, serviceName := range s.DependsOn {
			if _, ok := body.Services[serviceName]; !ok || serviceName == service {
				return body, "", ErrInvalid
			}
		}
		fromFile := map[string]string{}
		for _, file := range s.EnvFile {
			full, err := under(dir, file)
			if err != nil {
				return body, "", err
			}
			data, err := readFile(full)
			if err != nil {
				return body, "", err
			}
			vars, err := applications.ParseEnv(string(data))
			if err != nil {
				return body, "", ErrInvalid
			}
			for _, item := range vars {
				fromFile[item.Name] = item.Value
			}
		}
		for key, value := range s.Environment {
			if !validVariable.MatchString(key) || len(value) > 4096 || strings.ContainsRune(value, 0) {
				return body, "", ErrInvalid
			}
			fromFile[key] = value
		}
		if len(fromFile) > 200 {
			return body, "", ErrInvalid
		}
		for _, cmd := range s.Command {
			if len(cmd) > 4096 || strings.ContainsRune(cmd, 0) {
				return body, "", ErrInvalid
			}
		}
		s.Environment = fromFile
		body.Services[service] = s
	}
	normalized, _ := json.Marshal(body)
	digest := sha256.New()
	_, _ = digest.Write(raw)
	_, _ = digest.Write([]byte{0})
	_, _ = digest.Write(normalized)
	return body, hex.EncodeToString(digest.Sum(nil)), nil
}
func validPort(value string) bool {
	parts := strings.Split(value, ":")
	if len(parts) != 3 || parts[0] != "127.0.0.1" {
		return false
	}
	target, protocol, _ := strings.Cut(parts[2], "/")
	if protocol != "" && protocol != "tcp" && protocol != "udp" {
		return false
	}
	host, err := strconv.Atoi(parts[1])
	port, bad := strconv.Atoi(target)
	return err == nil && bad == nil && host >= 1024 && host <= 65535 && port >= 1 && port <= 65535
}
func validVolume(value string, volumes map[string]volumeSpec) bool {
	p := strings.Split(value, ":")
	if len(p) < 2 || len(p) > 3 || len(p) == 3 && p[2] != "ro" && p[2] != "rw" {
		return false
	}
	if _, ok := volumes[p[0]]; !ok {
		return false
	}
	target := p[1]
	if target == "/" || !strings.HasPrefix(target, "/") || path.Clean(target) != target || strings.ContainsAny(target, "\x00$\\") || strings.HasSuffix(target, ".sock") {
		return false
	}
	for _, unsafe := range []string{"/proc", "/sys", "/dev", "/run", "/var/run", "/etc"} {
		if target == unsafe || strings.HasPrefix(target, unsafe+"/") {
			return false
		}
	}
	return true
}
func (s spec) effective() ([]byte, error) {
	copy := s
	copy.Services = make(map[string]serviceSpec, len(s.Services))
	for name, v := range s.Services {
		env := make(map[string]string, len(v.Environment))
		for k, s := range v.Environment {
			env[k] = strings.ReplaceAll(s, "$", "$$")
		}
		v.Environment = env
		v.Command = append([]string(nil), v.Command...)
		for i, s := range v.Command {
			v.Command[i] = strings.ReplaceAll(s, "$", "$$")
		}
		copy.Services[name] = v
	}
	return json.Marshal(copy)
}
