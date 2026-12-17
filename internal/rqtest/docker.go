package rqtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// The few calls of the Docker Engine API that the cluster needs, over its socket (no docker program is run). API 1.44 is Docker 25 and later.
const dockerAPI = "http://docker/v1.44"

var dockerHTTP = &http.Client{
	Timeout: 5 * time.Minute, // a pull of the image
	Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", "/var/run/docker.sock")
	}},
}

// dockerCall sends one call; a body is sent as JSON, and an answer of 300 or more is an error with its text.
func dockerCall(method, path string, body any) ([]byte, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, dockerAPI+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := dockerHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("docker %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return data, fmt.Errorf("docker %s %s: %d %s", method, path, resp.StatusCode, bytes.TrimSpace(data))
	}
	return data, nil
}

// pull fetches the image when it is not here yet.
func pull(image string) error {
	if _, err := dockerCall("GET", "/images/"+url.PathEscape(image)+"/json", nil); err == nil {
		return nil
	}
	_, err := dockerCall("POST", "/images/create?fromImage="+url.QueryEscape(image), nil)
	return err
}

// runNode creates and starts the container of one node, its API published on a port of 127.0.0.1 that Docker chooses.
func runNode(name, network string, tmpfs bool, cmd []string) error {
	host := map[string]any{
		"NetworkMode":  network,
		"PortBindings": map[string]any{"4001/tcp": []map[string]string{{"HostIp": "127.0.0.1", "HostPort": ""}}},
	}
	if tmpfs {
		host["Tmpfs"] = map[string]string{"/rqlite/file": "rw,size=512m,mode=1777"}
	}
	spec := map[string]any{"Image": Image, "Hostname": name, "Cmd": cmd, "ExposedPorts": map[string]any{"4001/tcp": map[string]any{}}, "HostConfig": host}
	if _, err := dockerCall("POST", "/containers/create?name="+url.QueryEscape(name), spec); err != nil {
		return err
	}
	_, err := dockerCall("POST", "/containers/"+url.PathEscape(name)+"/start", nil)
	return err
}

// hostPort is the port of 127.0.0.1 that the API of a running node is published on.
func hostPort(name string) (int, error) {
	data, err := dockerCall("GET", "/containers/"+url.PathEscape(name)+"/json", nil)
	if err != nil {
		return 0, err
	}
	var c struct {
		NetworkSettings struct {
			Ports map[string][]struct{ HostPort string }
		}
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return 0, err
	}
	b := c.NetworkSettings.Ports["4001/tcp"]
	if len(b) == 0 {
		return 0, fmt.Errorf("docker: %s publishes no port", name)
	}
	return strconv.Atoi(b[0].HostPort)
}

// logTail is the end of a container's log (as Docker gives it, with the headers of its stream).
func logTail(name string) string {
	data, _ := dockerCall("GET", "/containers/"+url.PathEscape(name)+"/logs?stdout=1&stderr=1&tail=30", nil)
	return string(bytes.ToValidUTF8(data, nil))
}
