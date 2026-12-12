//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func quietCommand(command *exec.Cmd) { command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

func openReadOnlyDevice(ctx context.Context, device string) (*os.File, error) {
	return nil, fmt.Errorf("Direct Linux-card access is currently supported on macOS. Use a readable recordings folder on Windows.")
}
