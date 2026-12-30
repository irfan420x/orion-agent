package main

import (
	"context"
	"os"

	"github.com/irfan/orion/internal/winhost"
)

func main() {
	os.Exit(winhost.Main(context.Background(), true, false))
}
