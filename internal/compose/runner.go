package compose

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Runner interface {
	Available(context.Context) bool
	Apply(context.Context, string, string, string, []byte) error
}
type CLI struct {
	binary     string
	host       string
	standalone bool
}

func NewCLI(socket string) *CLI {
	binary, _ := exec.LookPath("docker")
	if strings.HasPrefix(socket, "/") {
		socket = "unix://" + socket
	}
	if strings.HasPrefix(socket, "npipe:////./pipe/") {
		if standalone, err := exec.LookPath("docker-compose"); err == nil {
			return &CLI{binary: standalone, host: socket, standalone: true}
		}
	}
	return &CLI{binary: binary, host: socket}
}
func (c *CLI) command(ctx context.Context, configDir string, args ...string) *exec.Cmd {
	flags := []string{"--host", c.host}
	if !c.standalone {
		flags = append(flags, "compose")
	}
	flags = append(flags, args...)
	cmd := exec.CommandContext(ctx, c.binary, flags...)
	// The explicitly selected daemon and project input are authoritative.
	for _, name := range []string{"PATH", "Path", "SystemRoot", "TEMP", "TMP", "TMPDIR", "LANG"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	// Preserve the CLI's normal system plugin discovery and exclude Compose overrides.
	cmd.Env = append(cmd.Env, "DOCKER_CONFIG="+configDir)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	cmd.WaitDelay = time.Second
	return cmd
}
func (c *CLI) Available(ctx context.Context) bool {
	if c.binary == "" || !(strings.HasPrefix(c.host, "unix:///") || strings.HasPrefix(c.host, "npipe:////./pipe/")) {
		return false
	}
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	private, err := os.MkdirTemp("", "infralite-compose-cli-")
	if err != nil {
		return false
	}
	defer os.Remove(private)
	return c.command(check, private, "version", "--short").Run() == nil
}
func (c *CLI) Apply(ctx context.Context, name, dir, action string, data []byte) error {
	return c.apply(ctx, name, dir, action, "", data)
}
func (c *CLI) apply(ctx context.Context, name, dir, action, service string, data []byte) error {
	if !c.Available(ctx) {
		return ErrUnavailable
	}
	env, err := os.CreateTemp("", "infralite-compose-env-")
	if err != nil {
		return ErrUnavailable
	}
	defer os.Remove(env.Name())
	if err = env.Close(); err != nil {
		return ErrUnavailable
	}
	args := []string{"--project-name", name, "--project-directory", dir, "--env-file", env.Name(), "-f", "-"}
	switch action {
	case "up":
		args = append(args, "up", "--detach", "--no-build", "--pull", "never")
	case "stop", "start", "restart":
		args = append(args, action)
		if service != "" {
			if !validName.MatchString(service) {
				return ErrInvalid
			}
			if action == "restart" {
				args = append(args, "--no-deps")
			}
			args = append(args, service)
		}
	default:
		return ErrInvalid
	}
	private, err := os.MkdirTemp("", "infralite-compose-cli-")
	if err != nil {
		return ErrUnavailable
	}
	defer os.Remove(private)
	cmd := c.command(ctx, private, args...)
	cmd.Stdin = bytes.NewReader(data)
	if err = cmd.Run(); err != nil {
		return ErrUnavailable
	}
	return nil
}
