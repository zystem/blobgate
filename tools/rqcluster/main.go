// Command rqcluster starts a cluster of rqlite nodes in Docker and one address in front of it that sends each connection to a ready node in turn (as a Service of Kubernetes), for the tests:
//
//	go run ./tools/rqcluster -nodes 3 -listen 127.0.0.1:4001
//
// It prints the address once the cluster has a leader and every node is ready, and removes the containers when it is stopped (SIGINT, SIGTERM). The tests are then run with
// BLOBGATE_RQLITE_URL set to that address. A single rqlite node is not used for the tests: it has no forwarding to a leader and no election (see internal/rqtest).
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/zystem/blobgate/internal/rqtest"
)

func main() {
	nodes := flag.Int("nodes", 3, "the number of rqlite nodes (at least 2)")
	listen := flag.String("listen", "127.0.0.1:4001", "the address in front of the cluster")
	flag.Parse()
	c, err := rqtest.Start(rqtest.Options{Nodes: *nodes, Listen: *listen, Name: fmt.Sprintf("blobgate-rqcluster-%d", os.Getpid())})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer c.Close()
	fmt.Printf("rqlite: %d nodes, leader %s, at %s\n", len(c.Nodes), c.Leader(), c.URL)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
}
