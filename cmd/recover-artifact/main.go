package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

func recoverArtifact(key, id, source, output string) error {
	if !regexp.MustCompile("^[a-f0-9]{64}$").MatchString(id) || key == "" || source == "" || output == "" {
		return fmt.Errorf("provide key, backup ID, input and a new output path")
	}
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	sealed, err := io.ReadAll(io.LimitReader(f, (32<<20)+65))
	if err != nil {
		return err
	}
	if len(sealed) > (32<<20)+64 {
		return fmt.Errorf("encrypted archive exceeds limit")
	}
	plain, err := platform.NewSecrets(key).OpenArtifact(id, sealed)
	if err != nil {
		return err
	}
	defer clear(plain)
	out, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = out.Write(plain); err != nil {
		out.Close()
		os.Remove(output)
		return err
	}
	if err = out.Sync(); err != nil {
		out.Close()
		os.Remove(output)
		return err
	}
	if err = out.Close(); err != nil {
		os.Remove(output)
		return err
	}
	return nil
}

func main() {
	key := flag.String("key", "", "Path to separately recovered master key")
	id := flag.String("id", "", "Original backup ID")
	input := flag.String("input", "", "Encrypted artifact path")
	output := flag.String("output", "", "New plaintext file path")
	flag.Parse()
	if err := recoverArtifact(*key, *id, *input, *output); err != nil {
		fmt.Fprintln(os.Stderr, "Recovery failed:", err)
		os.Exit(1)
	}
	fmt.Println("Artifact authenticated and decrypted; review before use.")
}
