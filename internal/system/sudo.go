package system

import (
	"context"
	"os"
	"os/exec"
	"time"
)

// AcquireSudo asks for the sudo password once (on the terminal) and keeps the
// credentials fresh until ctx ends, so Steps can use `sudo -n` without ever
// prompting (ADR 0002).
func AcquireSudo(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "sudo", "-v", "-p", "[jboot] sudo password for %u: ")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	go func() {
		t := time.NewTicker(60 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = exec.CommandContext(ctx, "sudo", "-n", "-v").Run()
			}
		}
	}()
	return nil
}
