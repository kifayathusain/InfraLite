package postgres

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestConnectionFormatsEscapeNamesAndPasswords(t *testing.T) {
	const password = `päss:/@#?;"'\ space`
	const role = "role +@"
	const database = "db name/@"
	endpoint := connectionDetails{Host: "::1", Port: 15432, TLS: "verify-full"}
	list := connectionFormats(endpoint, role, database, password)
	for name, scheme := range map[string]string{"uri": "postgresql", "sqlalchemy": "postgresql+psycopg"} {
		parsed, err := url.Parse(list[name])
		if err != nil {
			t.Fatal(err)
		}
		got, ok := parsed.User.Password()
		if !ok || got != password || parsed.User.Username() != role || parsed.Path != "/"+database || parsed.Host != "[::1]:15432" || parsed.Scheme != scheme || parsed.Query().Get("sslmode") != "verify-full" {
			t.Fatalf("malformed %s format", name)
		}
	}
	var node map[string]any
	if err := json.Unmarshal([]byte(list["node"]), &node); err != nil || node["password"] != password || node["user"] != role || node["database"] != database {
		t.Fatal("node format did not round trip")
	}
	if !strings.Contains(list["npgsql"], `Password="päss:/@#?;""'\ space"`) ||
		!strings.HasPrefix(list["jdbc"], "jdbc:postgresql://[::1]:15432/db%20name%2F@?sslmode=verify-full\n") ||
		!strings.Contains(list["jdbc"], `password=p\u00E4ss\:/@\#?;"'\\\ space`) ||
		!strings.Contains(list["env"], `export PGPASSWORD='päss:/@#?;"'"'"'\ space'`) {
		t.Fatal("driver-specific escaping changed")
	}
	masked := connectionFormats(endpoint, role, database, "")
	if strings.Contains(masked["node"], "password") || strings.Contains(masked["env"], "PGPASSWORD") {
		t.Fatal("an unknown password must be omitted")
	}
}

func TestClientEndpointSeparatesPrivateAndForwardedPorts(t *testing.T) {
	i := Instance{Endpoint: Endpoint{Host: "172.18.0.3", Port: 5432, TLS: "disable"}, PrivateName: "infralite-pg-fixture"}
	private, err := clientEndpoint(i, connectionRequest{Endpoint: "private"})
	if err != nil || private.Host != i.PrivateName || private.Port != 5432 {
		t.Fatal(private, err)
	}
	if _, err = clientEndpoint(i, connectionRequest{Endpoint: "registered"}); err == nil {
		t.Fatal("bridge address was presented as a registered host")
	}
	forwarded, err := clientEndpoint(i, connectionRequest{Endpoint: "tunnel", TunnelPort: 15432})
	if err != nil || forwarded.Host != "127.0.0.1" || forwarded.Port != 15432 || forwarded.TunnelTarget != "172.18.0.3:5432" {
		t.Fatal(forwarded, err)
	}
	var s Service
	if err = s.ConnectionSettings(nil, "https://admin.test/pgadmin"); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"https://user:pass@admin.test/", "https://admin.test/?password=public", "javascript:alert(1)", "http://admin.test/"} {
		if err = s.ConnectionSettings(nil, u); err == nil {
			t.Fatal("unsafe pgAdmin shortcut accepted")
		}
	}
}
