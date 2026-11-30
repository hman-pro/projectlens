package main

import (
	"context"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

// TestInterruptContextCancelsOnSIGINT: the first SIGINT cancels the root
// context instead of killing the process, and commands see it.
func TestInterruptContextCancelsOnSIGINT(t *testing.T) {
	ctx, stop := interruptContext(context.Background())
	defer stop()

	seen := make(chan context.Context, 1)
	cmd := &cobra.Command{Use: "probe", RunE: func(cmd *cobra.Command, _ []string) error {
		seen <- cmdContext(cmd)
		return nil
	}}
	cmd.SetArgs(nil)
	if err := cmd.ExecuteContext(ctx); err != nil {
		t.Fatal(err)
	}
	cmdCtx := <-seen

	if err := syscall.Kill(syscall.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cmdCtx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("SIGINT did not cancel the command context")
	}
}

func TestCmdContextFallsBackToBackground(t *testing.T) {
	if cmdContext(&cobra.Command{}) == nil {
		t.Fatal("nil context")
	}
}
