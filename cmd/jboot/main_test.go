package main

import (
	"bytes"
	"strings"
	"testing"
)

// These cases end before the Run lifecycle, so they touch nothing.
func TestRunMainUsage(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		tty      bool
		wantCode int
		wantOut  string
		wantErr  string
	}{
		{"help", []string{"-h"}, false, 0, "--ssh-email <value>", ""},
		{"help lists option flags", []string{"--help"}, false, 0, "--zsh-no-chsh", ""},
		{"version", []string{"version"}, false, 0, "dev", ""},
		{"list hides base", []string{"list"}, false, 0, "Docker\n  docker       from Docker's official apt repository\n  lazydocker   terminal UI for Docker  (requires docker)", ""},
		{"no args without a TTY behaves like --yes", nil, false, 2, "", "name the Steps"},
		{"--yes and nothing chosen", []string{"--yes"}, true, 2, "", "name the Steps"},
		{"install and nothing chosen", []string{"install", "--dry-run"}, true, 2, "", "name the Steps"},
		{"unknown flag", []string{"--bogus"}, false, 2, "", "unknown option: --bogus"},
		{"unknown step", []string{"install", "emacs"}, false, 2, "", `unknown step "emacs"`},
		{"missing option value", []string{"install", "ssh", "--ssh-email"}, false, 2, "", "--ssh-email needs a value"},
		{"install without Steps in a TTY", []string{"install"}, true, 2, "", "name the Steps"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			defer func() {
				if strings.Contains(out.String(), "summary-json") {
					t.Errorf("the hidden --summary-json flag is in the output:\n%s", out.String())
				}
			}()
			code := runMain(tt.args, tt.tty, false, &out, &errb)
			if code != tt.wantCode {
				t.Errorf("exit = %d, want %d\nstderr: %s", code, tt.wantCode, errb.String())
			}
			if !strings.Contains(out.String(), tt.wantOut) {
				t.Errorf("stdout missing %q:\n%s", tt.wantOut, out.String())
			}
			if !strings.Contains(errb.String(), tt.wantErr) {
				t.Errorf("stderr missing %q:\n%s", tt.wantErr, errb.String())
			}
			if strings.Contains(out.String(), "base ") {
				t.Errorf("hidden base shown:\n%s", out.String())
			}
		})
	}
}
