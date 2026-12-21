package platform

import (
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	ContainerLoopback bool
	LogBootstrapToken bool
	DockerSocket      string
	Addr              string
	Origin            string
	DataDir           string
	Mode              string
}

func ConfigFrom(get func(string) string) (Config, error) {
	c := Config{Addr: get("INFRALITE_ADDR"), Origin: get("INFRALITE_ORIGIN"), DataDir: get("INFRALITE_DATA_DIR"), Mode: get("INFRALITE_MODE")}
	c.ContainerLoopback = get("INFRALITE_CONTAINER_LOOPBACK") == "1"
	c.DockerSocket = get("INFRALITE_DOCKER_SOCKET")
	if c.DockerSocket == "" {
		c.DockerSocket = "/var/run/docker.sock"
	}
	if c.Addr == "" {
		c.Addr = "127.0.0.1:8080"
	}
	if c.Mode == "" {
		c.Mode = "demo"
	}
	if c.Mode != "demo" && c.Mode != "local" {
		return c, fmt.Errorf("INFRALITE_MODE must be demo or local")
	}
	c.LogBootstrapToken = get("INFRALITE_LOG_BOOTSTRAP_TOKEN") == "1"
	if c.DataDir == "" {
		c.DataDir = filepath.Join("data", c.Mode)
	}
	host, port, err := net.SplitHostPort(c.Addr)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number < 1 || number > 65535 {
		return c, fmt.Errorf("INFRALITE_ADDR must be host:port")
	}
	if c.Origin == "" {
		c.Origin = "http://" + c.Addr
	}
	u, err := url.Parse(c.Origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return c, fmt.Errorf("INFRALITE_ORIGIN must be an exact HTTP or HTTPS origin")
	}
	if u.Scheme == "http" && (!loopback(u.Hostname()) || (!loopback(host) && !(host == "" && c.ContainerLoopback))) {
		return c, fmt.Errorf("HTTP requires a loopback origin and listener, or explicit container loopback mapping")
	}
	if strings.ContainsAny(c.Origin, "#?") {
		return c, fmt.Errorf("INFRALITE_ORIGIN must omit query and fragment")
	}
	return c, nil
}

func loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}
