// Package docker is a minimal Docker Engine API client: it inspects, stops and
// starts containers and runs fixed argument lists inside them. No shell is ever
// involved.
package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrNotFound means no container has the requested name.
var ErrNotFound = errors.New("container not found")

// ErrNoImage means a container cannot be made because its image is gone.
var ErrNoImage = errors.New("the image does not exist")

// Client talks to the daemon over its Unix socket.
type Client struct {
	http   *http.Client
	socket string
}

// New returns a client for the socket at path.
func New(path string) *Client {
	return &Client{socket: path, http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
	}}}
}

// Container is what the runner needs to know about a container.
type Container struct {
	ID      string
	Running bool
	Env     map[string]string
	// Image and Cmd are what a scratch copy of the container is made from.
	Image  string
	Cmd    []string
	Labels map[string]string
}

func (c *Client) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	resp, err := c.send(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if err := check(resp); err != nil {
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

// check turns an unsuccessful response into an error.
func check(resp *http.Response) error {
	if resp.StatusCode < 300 {
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNotFound {
		// The daemon says what it did not find: not always a container.
		return notFound(daemonMessage(msg))
	}
	return fmt.Errorf("Docker returned %s: %s", resp.Status, strings.TrimSpace(string(msg)))
}

// notFound is a 404 with the daemon's explanation. It is an ErrNotFound.
type notFound string

func (n notFound) Error() string { return ErrNotFound.Error() + " (" + string(n) + ")" }
func (n notFound) Unwrap() error { return ErrNotFound }

// daemonMessage takes the text out of Docker's error replies.
func daemonMessage(body []byte) string {
	var reply struct{ Message string }
	if json.Unmarshal(body, &reply) == nil && reply.Message != "" {
		return reply.Message
	}
	return strings.TrimSpace(string(body))
}

func (c *Client) send(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach Docker: %w", err)
	}
	return resp, nil
}

func (c *Client) json(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.do(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

// Inspect looks a container up by its exact name (not an ID prefix).
func (c *Client) Inspect(ctx context.Context, name string) (Container, error) {
	var raw struct {
		ID     string `json:"Id"`
		Name   string
		State  struct{ Running bool }
		Image  string
		Config struct {
			Env, Cmd []string
			Labels   map[string]string
		}
	}
	if err := c.json(ctx, http.MethodGet, "/containers/"+url.PathEscape(name)+"/json", nil, &raw); err != nil {
		return Container{}, err
	}
	if raw.Name != "/"+name {
		return Container{}, ErrNotFound
	}
	out := Container{ID: raw.ID, Running: raw.State.Running, Env: map[string]string{}, Image: raw.Image, Cmd: raw.Config.Cmd, Labels: raw.Config.Labels}
	for _, kv := range raw.Config.Env {
		k, v, _ := strings.Cut(kv, "=")
		out.Env[k] = v
	}
	return out, nil
}

// Exec runs argv inside a container, streaming its standard output to stdout.
// A non-zero exit status is an error carrying the end of standard error.
func (c *Client) Exec(ctx context.Context, id string, argv, env []string, stdout io.Writer) error {
	return c.ExecAs(ctx, id, "", argv, env, stdout)
}

// ExecAs is Exec as a given user of the container; "" is its default user.
func (c *Client) ExecAs(ctx context.Context, id, user string, argv, env []string, stdout io.Writer) error {
	var created struct {
		ID string `json:"Id"`
	}
	err := c.json(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/exec", map[string]any{
		"Cmd": argv, "Env": env, "User": user, "AttachStdout": true, "AttachStderr": true,
	}, &created)
	if err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodPost, "/exec/"+created.ID+"/start", map[string]any{"Detach": false, "Tty": false})
	if err != nil {
		if ctx.Err() != nil {
			return c.cancelled(ctx, id, created.ID, argv[0])
		}
		return err
	}
	defer resp.Body.Close()
	stderr := &tail{max: 2048}
	if err := demux(resp.Body, stdout, stderr); err != nil {
		if ctx.Err() != nil {
			return c.cancelled(ctx, id, created.ID, argv[0])
		}
		return err
	}
	var state struct {
		Running  bool
		ExitCode int
	}
	if err := c.json(ctx, http.MethodGet, "/exec/"+created.ID+"/json", nil, &state); err != nil {
		return err
	}
	if state.Running || state.ExitCode != 0 {
		return fmt.Errorf("%s exited with status %d: %s", argv[0], state.ExitCode, strings.TrimSpace(string(stderr.buf)))
	}
	return nil
}

// execGrace is how long a cancelled command is given to end.
var execGrace = 10 * time.Second

// cancelled follows a command whose context ended. Docker does not stop an
// exec when its connection closes: the command runs on until it ends or next
// writes output. Docker has no way to stop it, so the client waits a while
// for it to end, and says so if it does not. The error wraps ctx.Err().
func (c *Client) cancelled(ctx context.Context, container, execID, name string) error {
	wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), execGrace)
	defer cancel()
	for {
		var state struct{ Running bool }
		err := c.json(wait, http.MethodGet, "/exec/"+execID+"/json", nil, &state)
		if err == nil && !state.Running {
			return ctx.Err()
		}
		select {
		case <-wait.Done():
			log.Printf("Docker: %s in container %s was stopped here but is still running there; "+
				"it ends by itself or when it next writes output, or restart the container", name, container)
			return fmt.Errorf("%w (%s may still be running in container %s)", ctx.Err(), name, container)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// demux splits Docker's multiplexed stream: an 8 byte header (stream type,
// three zeros, big-endian length) before each chunk.
func demux(r io.Reader, stdout, stderr io.Writer) error {
	var header [8]byte
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("Docker output was cut off: %w", err)
		}
		w := stdout
		if header[0] == 2 {
			w = stderr
		}
		n := int64(binary.BigEndian.Uint32(header[4:]))
		if _, err := io.CopyN(w, r, n); err != nil {
			return fmt.Errorf("copying command output: %w", err)
		}
	}
}

// tail keeps the last max bytes written to it.
type tail struct {
	buf []byte
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}
