package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

func TestRecoverArtifact(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	if err := platform.InitKey(key); err != nil {
		t.Fatal(err)
	}
	id := platform.RandomToken()
	raw, err := platform.NewSecrets(key).ProtectArtifact(id, []byte("fixture"))
	if err != nil {
		t.Fatal(err)
	}
	source, out := filepath.Join(dir, "sealed"), filepath.Join(dir, "out")
	if err = os.WriteFile(source, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = recoverArtifact(key, platform.RandomToken(), source, out); err == nil {
		t.Fatal("wrong artifact ID accepted")
	}
	if err = recoverArtifact(key, id, source, out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != "fixture" {
		t.Fatal(string(got), err)
	}
	if err = recoverArtifact(key, id, source, out); err == nil {
		t.Fatal("output overwritten")
	}
}
