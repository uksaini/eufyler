//go:build !windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

func quietCommand(command *exec.Cmd) {}

// authopen asks macOS for a right scoped to this path and passes back an
// O_RDONLY descriptor. The application never runs with administrator privileges.
func openReadOnlyDevice(ctx context.Context, device string) (*os.File, error) {
	if runtime.GOOS != "darwin" {
		return os.Open(device)
	}
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	parent, child := os.NewFile(uintptr(pair[0]), "auth-parent"), os.NewFile(uintptr(pair[1]), "auth-child")
	connection, err := net.FileConn(parent)
	parent.Close()
	if err != nil {
		child.Close()
		return nil, err
	}
	defer connection.Close()
	if deadline, ok := ctx.Deadline(); ok {
		connection.SetDeadline(deadline)
	} else {
		connection.SetDeadline(time.Now().Add(2 * time.Minute))
	}
	cmd := exec.CommandContext(ctx, "/usr/libexec/authopen", "-stdoutpipe", "-o", "0", device)
	var diagnostics bytes.Buffer
	cmd.Stdout = child
	cmd.Stderr = &diagnostics
	cmd.WaitDelay = 300 * time.Millisecond
	if err = cmd.Start(); err != nil {
		child.Close()
		return nil, err
	}
	child.Close()
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			connection.Close()
		case <-done:
		}
	}()
	defer close(done)
	control := make([]byte, syscall.CmsgSpace(16))
	_, count, flags, _, readErr := connection.(*net.UnixConn).ReadMsgUnix(make([]byte, 1), control)
	if readErr != nil {
		cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	messages, parseErr := syscall.ParseSocketControlMessage(control[:count])
	descriptors := []int{}
	for _, message := range messages {
		rights, e := syscall.ParseUnixRights(&message)
		if e == nil {
			descriptors = append(descriptors, rights...)
		}
	}
	success := false
	defer func() {
		if !success {
			for _, fd := range descriptors {
				syscall.Close(fd)
			}
		}
	}()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("Card access was cancelled or timed out.")
	}
	if waitErr != nil || readErr != nil || parseErr != nil || flags&syscall.MSG_CTRUNC != 0 || len(descriptors) != 1 {
		return nil, fmt.Errorf("Read-only card access was not granted. Approve the macOS authorization prompt and allow removable-volume access if asked.")
	}
	fd := descriptors[0]
	mode, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFL, 0)
	if errno != 0 || mode&syscall.O_ACCMODE != syscall.O_RDONLY {
		return nil, fmt.Errorf("The card was not opened read-only.")
	}
	syscall.CloseOnExec(fd)
	file := os.NewFile(uintptr(fd), device)
	stat, err := file.Stat()
	if err != nil || stat.Mode()&os.ModeDevice == 0 {
		file.Close()
		descriptors = nil
		return nil, fmt.Errorf("The selected source is not a disk device.")
	}
	success = true
	return file, nil
}
