package system_test

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jnariai/jboot/internal/system"
	"github.com/jnariai/jboot/internal/system/systemtest"
)

func TestAptInstallUpdatesOncePerRun(t *testing.T) {
	ctx := context.Background()
	fake := &systemtest.Exec{}
	sys := system.New(system.Facts{}, fake, t.TempDir())

	if err := sys.AptInstall(ctx, "git", "curl"); err != nil {
		t.Fatal(err)
	}
	if err := sys.AptInstall(ctx, "zsh"); err != nil {
		t.Fatal(err)
	}
	sys.InvalidateAptLists()
	if err := sys.AptInstall(ctx, "docker-ce"); err != nil {
		t.Fatal(err)
	}
	if err := sys.AptInstall(ctx); err != nil { // nothing to install: no commands
		t.Fatal(err)
	}

	want := []string{
		"root: apt-get update",
		"root: apt-get install -y --no-install-recommends git curl",
		"root: apt-get install -y --no-install-recommends zsh",
		"root: apt-get update",
		"root: apt-get install -y --no-install-recommends docker-ce",
	}
	if got := fake.Lines(); !reflect.DeepEqual(got, want) {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, c := range fake.Cmds() {
		if !reflect.DeepEqual(c.Env, []string{"DEBIAN_FRONTEND=noninteractive"}) {
			t.Errorf("%s: env = %q, want DEBIAN_FRONTEND=noninteractive", systemtest.Line(c), c.Env)
		}
	}
}

func TestAptInstallFailedUpdateIsRetried(t *testing.T) {
	ctx := context.Background()
	fake := (&systemtest.Exec{}).On("apt-get update", systemtest.Result{Err: "exit status 100", Stderr: "network down"})
	sys := system.New(system.Facts{}, fake, t.TempDir())

	err := sys.AptInstall(ctx, "git")
	var ce *system.CommandError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "network down") {
		t.Fatalf("err = %v, want a CommandError with the stderr", err)
	}
	if fake.Count("apt-get install") != 0 {
		t.Error("installed after a failed update")
	}
	_ = sys.AptInstall(ctx, "git")
	if n := fake.Count("apt-get update"); n != 2 {
		t.Errorf("apt-get update ran %d times, want 2 (a failed update doesn't count)", n)
	}
}

func TestMissingPackages(t *testing.T) {
	fake := (&systemtest.Exec{}).
		On("dpkg-query", systemtest.Result{Err: "exit status 1", Stderr: "no packages found"}).
		On("dpkg-query -W -f=${db:Status-Status} git", systemtest.Result{Stdout: "installed"}).
		On("dpkg-query -W -f=${db:Status-Status} curl", systemtest.Result{Stdout: "config-files"})
	sys := system.New(system.Facts{}, fake, t.TempDir())

	got := sys.MissingPackages(context.Background(), "git", "curl", "zsh")
	if want := []string{"curl", "zsh"}; !reflect.DeepEqual(got, want) {
		t.Errorf("missing = %q, want %q", got, want)
	}
	for _, c := range fake.Cmds() {
		if c.Root {
			t.Errorf("%s ran as root", systemtest.Line(c))
		}
	}
}

func TestWriteRootFile(t *testing.T) {
	fake := &systemtest.Exec{}
	var content string
	fake.OnFunc("install", func(c system.Cmd) systemtest.Result {
		b, err := os.ReadFile(c.Args[3])
		if err != nil {
			return systemtest.Result{Err: err.Error()}
		}
		content = string(b)
		return systemtest.Result{}
	})
	sys := system.New(system.Facts{}, fake, t.TempDir())

	if err := sys.WriteRootFile(context.Background(), "/etc/apt/keyrings/x.asc", "key\n", "0644"); err != nil {
		t.Fatal(err)
	}
	cmds := fake.Cmds()
	if len(cmds) != 1 || !cmds[0].Root || cmds[0].Args[len(cmds[0].Args)-1] != "/etc/apt/keyrings/x.asc" {
		t.Fatalf("commands = %q", fake.Lines())
	}
	if content != "key\n" {
		t.Errorf("content = %q", content)
	}
}

// The system layer knows nothing about Steps (package doc).
func TestNoStepImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	more, _ := filepath.Glob(filepath.Join("systemtest", "*.go"))
	for _, name := range append(files, more...) {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if p := strings.Trim(imp.Path.Value, `"`); strings.HasPrefix(p, "github.com/jnariai/jboot/internal/step") {
				t.Errorf("%s imports %s", name, p)
			}
		}
	}
}
