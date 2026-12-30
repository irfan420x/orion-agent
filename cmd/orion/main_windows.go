package main

import (
	"context"
	"os"
	"syscall"

	"github.com/irfan/orion/internal/winhost"
)

func main() {
	var in, diag uint32
	interactive := syscall.GetConsoleMode(syscall.Handle(os.Stdin.Fd()), &in) == nil && syscall.GetConsoleMode(syscall.Handle(os.Stderr.Fd()), &diag) == nil
	os.Exit(winhost.Main(context.Background(), false, interactive))
}
