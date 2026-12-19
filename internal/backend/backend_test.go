package backend

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/cahyasetya/labctl/internal/catalog"
)

func TestUpNamesWhatHoldsThePort(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", ":0"} {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		port := l.Addr().(*net.TCPAddr).Port

		// The image does not exist, so nothing can start if the check fails.
		file := fmt.Sprintf("services: {a: {image: labctl.invalid/none, ports: ['%d:1']}}", port)
		err = New().Up(context.Background(), catalog.Service{Name: "porttest", Compose: []byte(file)})
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("port %d is already in use by ", port)) {
			t.Fatalf("listening on %s: got %v", addr, err)
		}
		if _, lookErr := exec.LookPath("lsof"); lookErr == nil && !strings.Contains(err.Error(), fmt.Sprintf("(pid %d)", os.Getpid())) {
			t.Errorf("should name this process: %v", err)
		}
	}
}

func TestFreePortIsNotInUse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	if portInUse(port) {
		t.Fatal("port is free")
	}
}
