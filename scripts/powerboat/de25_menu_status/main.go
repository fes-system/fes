// Command de25-menu-status prints one runtime status JSON line.
//
// The exact-head runner copies this binary to a DE25 kit and runs it there.
// It dials the local mister-runtime socket, sends one protocol-2 status
// request, and writes the reply. It does not map a framebuffer.
package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

func main() {
	path := "/run/mister-runtime.sock"
	switch len(os.Args) {
	case 1:
	case 2:
		path = os.Args[1]
	default:
		fmt.Fprintln(os.Stderr, "usage: de25-menu-status [socket]")
		os.Exit(2)
	}
	if err := run(path, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "de25-menu-status:", err)
		os.Exit(1)
	}
}

func run(path string, out io.Writer) error {
	conn, err := net.DialTimeout("unix", path, 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if _, err := io.WriteString(conn, "{\"protocol\":2,\"operation\":\"status\"}\n"); err != nil {
		return err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return err
	}
	_, err = out.Write(line)
	return err
}
