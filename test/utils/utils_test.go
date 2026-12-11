package utils

import (
	"os"
	"testing"
)

func TestResolveKubectlPath(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		t.Setenv("KUBECTL_PATH", "x")
		os.Unsetenv("KUBECTL_PATH")
		if got := resolveKubectlPath(); got != "kubectl" {
			t.Fatalf("got %q, want kubectl", got)
		}
	})
	t.Run("empty", func(t *testing.T) {
		t.Setenv("KUBECTL_PATH", "")
		if got := resolveKubectlPath(); got != "kubectl" {
			t.Fatalf("got %q, want kubectl", got)
		}
	})
	t.Run("set", func(t *testing.T) {
		t.Setenv("KUBECTL_PATH", "/tmp/kubectl")
		if got := resolveKubectlPath(); got != "/tmp/kubectl" {
			t.Fatalf("got %q, want /tmp/kubectl", got)
		}
	})
}
