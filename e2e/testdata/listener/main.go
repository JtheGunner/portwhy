// Command listener is the server inside the containers of the Docker end-to-end
// tests: it accepts and closes TCP connections on port 8080.
package main

import (
	"fmt"
	"net"
	"os"
)

func main() {
	l, err := net.Listen("tcp", ":8080")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			os.Exit(2)
		}
		_ = c.Close()
	}
}
