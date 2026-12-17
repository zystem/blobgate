// Package rqtest starts a cluster of rqlite nodes in Docker for the tests, and one address in front of it that sends each connection to a ready node in turn, as a Service of Kubernetes with a
// readiness probe on /readyz does. A single rqlite node is never a test of what the program meets in production: it has no forwarding to a leader, no election and no change of leader (a node
// that sends a call on to the leader tries it at least twice by itself, which a single node never does). So the tests use at least two nodes, and reach them through this address.
package rqtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Image is the rqlite the tests use (and CI: tools/rqcluster). It is not taken from the environment: nothing outside the code chooses what is run.
const Image = "rqlite/rqlite:10.5.1"

// Options says what cluster to start.
type Options struct {
	Nodes  int    // at least 2
	Listen string // the address in front of the cluster; "" is 127.0.0.1 with a port the kernel chooses
	Disk   bool   // keep the data in the container, so that a node stopped and started again has it (by default it is in a tmpfs, which is faster)
	Name   string // the start of the names of the containers and the network; "" is blobgate-test-rq-<pid>-<n>
}

// Node is one rqlite of the cluster: its container and the port of its HTTP API on 127.0.0.1.
type Node struct {
	Name string
	Port int
}

// Cluster is a running cluster and the address in front of it.
type Cluster struct {
	URL   string // http://127.0.0.1:<port>, the address the program is given
	Nodes []Node // read by the test's own goroutine; StartAgain changes a port (under mu)
	mu    sync.RWMutex
	net   string
	ln    net.Listener
	ready []atomic.Bool
	next  atomic.Uint32
	done  chan struct{}
	once  sync.Once
}

var started atomic.Int32

// Start starts the nodes, waits until they are one cluster with a leader and every node is ready, and opens the address in front of them. Close removes it all.
func Start(o Options) (*Cluster, error) {
	if o.Nodes < 2 {
		return nil, errors.New("rqtest: a cluster has at least two nodes")
	}
	name := o.Name
	if name == "" {
		name = fmt.Sprintf("blobgate-test-rq-%d-%d", os.Getpid(), started.Add(1))
	}
	c := &Cluster{net: name, done: make(chan struct{}), ready: make([]atomic.Bool, o.Nodes)}
	if err := pull(Image); err != nil {
		return nil, fmt.Errorf("rqtest: %w", err)
	}
	if _, err := dockerCall("POST", "/networks/create", map[string]any{"Name": name}); err != nil {
		return nil, fmt.Errorf("rqtest: %w", err)
	}
	var join []string
	for i := 1; i <= o.Nodes; i++ {
		join = append(join, fmt.Sprintf("%s-%d:4002", name, i))
	}
	for i := 1; i <= o.Nodes; i++ {
		n := fmt.Sprintf("%s-%d", name, i)
		c.Nodes = append(c.Nodes, Node{Name: n})
		if err := runNode(n, name, !o.Disk, []string{"-fk", "-disco-mode=", "-bootstrap-expect", strconv.Itoa(o.Nodes), "-join", strings.Join(join, ",")}); err != nil {
			c.Close()
			return nil, fmt.Errorf("rqtest: %w", err)
		}
		port, err := hostPort(n)
		if err != nil {
			c.Close()
			return nil, fmt.Errorf("rqtest: %w", err)
		}
		c.Nodes[i-1].Port = port
	}
	end := time.Now().Add(90 * time.Second)
	for !c.whole() {
		if time.Now().After(end) {
			logs := logTail(c.Nodes[0].Name)
			c.Close()
			return nil, fmt.Errorf("rqtest: the nodes did not become one cluster with a leader in 90 s; the last lines of %s:\n%s", c.Nodes[0].Name, logs)
		}
		time.Sleep(300 * time.Millisecond)
	}
	listen := o.Listen
	if listen == "" {
		listen = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		c.Close()
		return nil, err
	}
	c.ln = ln
	c.URL = "http://" + ln.Addr().String()
	c.probe()
	go c.probeLoop()
	go c.serve()
	return c, nil
}

// whole says whether every node is ready, one of them is the leader and each sees all of them.
func (c *Cluster) whole() bool {
	leaders := 0
	for _, n := range c.Nodes {
		st, voters := c.Status(n)
		if voters != len(c.Nodes) || !c.readyz(n) {
			return false
		}
		if st == "Leader" {
			leaders++
		}
	}
	return leaders == 1
}

func (c *Cluster) readyz(n Node) bool {
	h := http.Client{Timeout: 400 * time.Millisecond}
	resp, err := h.Get(fmt.Sprintf("http://127.0.0.1:%d/readyz", n.Port))
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == 200
}

// nodes is a copy of the nodes, for the goroutines of the cluster.
func (c *Cluster) nodes() []Node {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]Node(nil), c.Nodes...)
}

func (c *Cluster) probe() {
	for i, n := range c.nodes() {
		c.ready[i].Store(c.readyz(n))
	}
}

func (c *Cluster) probeLoop() {
	for {
		select {
		case <-c.done:
			return
		case <-time.After(500 * time.Millisecond):
			c.probe()
		}
	}
}

// serve sends each connection to the ready nodes in turn, and to any node when none is ready; a node that does not take the connection is passed over.
func (c *Cluster) serve() {
	for {
		conn, err := c.ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = conn.Close() }()
			first, all := int(c.next.Add(1)), c.nodes()
			var order []Node
			for pass := 0; pass < 2 && len(order) == 0; pass++ {
				for k := range all {
					i := (first + k) % len(all)
					if pass == 1 || c.ready[i].Load() {
						order = append(order, all[i])
					}
				}
			}
			for _, n := range order {
				b, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", n.Port), time.Second)
				if err != nil {
					continue
				}
				defer func() { _ = b.Close() }()
				go func() { _, _ = io.Copy(b, conn); _ = b.Close() }()
				_, _ = io.Copy(conn, b)
				return
			}
		}()
	}
}

// Status is the Raft state of a node ("Leader", "Follower", ...) and the number of nodes it knows; "" and 0 when it does not answer.
func (c *Cluster) Status(n Node) (state string, nodes int) {
	h := http.Client{Timeout: 2 * time.Second}
	resp, err := h.Get(fmt.Sprintf("http://127.0.0.1:%d/status", n.Port))
	if err != nil {
		return "", 0
	}
	defer func() { _ = resp.Body.Close() }()
	var s struct {
		Store struct {
			Raft struct {
				State string `json:"state"`
			} `json:"raft"`
			Nodes []any `json:"nodes"`
		} `json:"store"`
	}
	if json.NewDecoder(resp.Body).Decode(&s) != nil {
		return "", 0
	}
	return s.Store.Raft.State, len(s.Store.Nodes)
}

// Leader is the name of the node that is the leader, among those given (all when none is given); "" when none says so.
func (c *Cluster) Leader(among ...Node) string {
	if len(among) == 0 {
		among = c.Nodes
	}
	for _, n := range among {
		if st, _ := c.Status(n); st == "Leader" {
			return n.Name
		}
	}
	return ""
}

// Kill ends a node at once (docker kill: no goodbye to the others).
func (c *Cluster) Kill(name string) error {
	_, err := dockerCall("POST", "/containers/"+url.PathEscape(name)+"/kill", nil)
	return err
}

// StartAgain starts a node that was killed; its port on 127.0.0.1 may change, and the address in front of the cluster follows it.
func (c *Cluster) StartAgain(name string) error {
	if _, err := dockerCall("POST", "/containers/"+url.PathEscape(name)+"/start", nil); err != nil {
		return err
	}
	port, err := hostPort(name)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.Nodes {
		if c.Nodes[i].Name == name {
			c.Nodes[i].Port = port
		}
	}
	return nil
}

// Close removes the address, the containers and the network.
func (c *Cluster) Close() {
	c.once.Do(func() {
		close(c.done)
		if c.ln != nil {
			_ = c.ln.Close()
		}
		for _, n := range c.nodes() {
			_, _ = dockerCall("DELETE", "/containers/"+url.PathEscape(n.Name)+"?force=1&v=1", nil)
		}
		_, _ = dockerCall("DELETE", "/networks/"+url.PathEscape(c.net), nil)
	})
}

// Size is the number of nodes the rqlite at url says its cluster has (its /status); the tests refuse a single node with it.
func Size(url string) (int, error) {
	h := http.Client{Timeout: 5 * time.Second}
	resp, err := h.Get(strings.TrimRight(url, "/") + "/status")
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	var s struct {
		Store struct {
			Nodes []any `json:"nodes"`
		} `json:"store"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return 0, err
	}
	return len(s.Store.Nodes), nil
}
