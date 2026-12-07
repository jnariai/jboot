package e2e

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSnapshotAndDiff(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("a", "one", 0o644)
	write("sub/b", "two", 0o600)
	write("gone", "x", 0o644)
	if err := os.Symlink("a", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	before, err := snapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if same, _ := snapshot(dir); diffSnapshots(before, same) != nil {
		t.Errorf("an unchanged tree differs: %v", diffSnapshots(before, same))
	}

	write("a", "ONE", 0o644)     // content
	write("sub/b", "two", 0o644) // mode only
	write("sub/new", "", 0o644)
	if err := os.Remove(filepath.Join(dir, "gone")); err != nil {
		t.Fatal(err)
	}
	after, err := snapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := diffSnapshots(before, after)
	want := []string{"added sub/new", "changed a", "changed sub/b", "removed gone"}
	if len(got) != len(want) {
		t.Fatalf("diff = %q, want %d entries like %q", got, len(want), want)
	}
	for i := range want {
		if len(got[i]) < len(want[i]) || got[i][:len(want[i])] != want[i] {
			t.Errorf("diff[%d] = %q, want it to start with %q", i, got[i], want[i])
		}
	}
}

func TestWithEnv(t *testing.T) {
	env := []string{"HOME=/root", "PATH=/bin", "ZSH_CUSTOM=/x", "A=1=2"}
	got := withEnv(env, []string{"HOME=/tmp/h", "NO_COLOR=1"}, "ZSH_CUSTOM")
	want := []string{"PATH=/bin", "A=1=2", "HOME=/tmp/h", "NO_COLOR=1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
