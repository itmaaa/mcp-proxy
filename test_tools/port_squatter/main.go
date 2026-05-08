// port_squatter 占住一个端口直到收到 SIGINT，用来测试 Bug-5 第二层修复：
// 外部进程占住 port 后，POST 一个 endpoint 用该 port 应该立即拿到 5xx。
package main

import (
	"fmt"
	"net"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: port_squatter <port>")
		os.Exit(1)
	}
	addr := ":" + os.Args[1]
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen %s failed: %v\n", addr, err)
		os.Exit(1)
	}
	defer ln.Close()
	fmt.Printf("squatting on %s, pid=%d\n", ln.Addr().String(), os.Getpid())
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		conn.Close()
	}
}
