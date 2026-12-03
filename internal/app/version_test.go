package app_test

import "testing"

func TestVersion(t *testing.T) {
	env := newTestEnv(t)
	env.version = "v0.3.1"

	out := env.run(t, "--version")

	want := "hyperctl version v0.3.1\n"
	if out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}
