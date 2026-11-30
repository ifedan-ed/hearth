// Command tcprelay passes TCP connections from one address to another. The
// browser tests use it so the office engines, in containers, can reach a
// test Hearth that listens on 127.0.0.1 only: it listens on the test
// network's gateway address (reachable from those containers and this
// machine alone, never from outside) and relays to Hearth.
//
//	go run ./scripts/tcprelay LISTEN TARGET
package main

import (
	"io"
	"log"
	"net"
	"os"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: tcprelay LISTEN TARGET")
	}
	ln, err := net.Listen("tcp", os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go relay(c, os.Args[2])
	}
}

// relay copies both ways until either side closes.
func relay(c net.Conn, target string) {
	defer c.Close()
	t, err := net.Dial("tcp", target)
	if err != nil {
		return
	}
	defer t.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(t, c); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, t); done <- struct{}{} }()
	<-done
}
