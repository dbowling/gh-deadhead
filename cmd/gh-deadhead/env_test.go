package main

import (
	"os"
	"strings"
	"testing"
)

// The developer's own settings must not leak into tests.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "deadhead-home")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", home)
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GH_DEADHEAD_") {
			_ = os.Unsetenv(k)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
