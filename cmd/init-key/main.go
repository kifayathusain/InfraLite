package main

import (
	"fmt"
	"os"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/init-key <new-key-file>")
		os.Exit(2)
	}
	if err := platform.InitKey(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "key initialization:", err)
		os.Exit(1)
	}
	fmt.Println("Master key file created.")
}
