package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Spec describes a throwaway container for a restore test. It has no network,
// no published ports and no mounts of its own.
type Spec struct {
	Name   string
	Image  string
	Cmd    []string
	Env    []string
	Labels map[string]string
}

// Create makes and starts a scratch container and returns its ID.
func (c *Client) Create(ctx context.Context, s Spec) (string, error) {
	var created struct {
		ID string `json:"Id"`
	}
	err := c.json(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(s.Name), map[string]any{
		"Image": s.Image, "Cmd": s.Cmd, "Env": s.Env, "Labels": s.Labels,
		"HostConfig": map[string]any{"NetworkMode": "none"},
	}, &created)
	var missing notFound
	if errors.As(err, &missing) {
		// Not an ErrNotFound: what is missing here is the image, not a container.
		return "", fmt.Errorf("%w (%s)", ErrNoImage, string(missing))
	}
	if err != nil {
		return "", err
	}
	resp, err := c.do(ctx, http.MethodPost, "/containers/"+created.ID+"/start", nil)
	if err != nil {
		return created.ID, err
	}
	return created.ID, resp.Body.Close()
}

// Remove deletes a container together with its anonymous volumes.
func (c *Client) Remove(ctx context.Context, id string) error {
	resp, err := c.do(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id)+"?force=true&v=true", nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// ListLabelled returns the IDs of all containers carrying label.
func (c *Client) ListLabelled(ctx context.Context, label string) ([]string, error) {
	filters, err := json.Marshal(map[string][]string{"label": {label}})
	if err != nil {
		return nil, err
	}
	var list []struct {
		ID string `json:"Id"`
	}
	if err := c.json(ctx, http.MethodGet, "/containers/json?all=true&filters="+url.QueryEscape(string(filters)), nil, &list); err != nil {
		return nil, err
	}
	ids := make([]string, len(list))
	for i, x := range list {
		ids[i] = x.ID
	}
	return ids, nil
}

// ExecInput runs argv inside a container, feeding it stdin. It takes over the
// HTTP connection, which is how Docker carries input to a command.
func (c *Client) ExecInput(ctx context.Context, id string, argv, env []string, stdin io.Reader) error {
	var created struct {
		ID string `json:"Id"`
	}
	err := c.json(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/exec", map[string]any{
		"Cmd": argv, "Env": env, "AttachStdin": true, "AttachStdout": true, "AttachStderr": true,
	}, &created)
	if err != nil {
		return err
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", c.socket)
	if err != nil {
		return fmt.Errorf("cannot reach Docker: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	body := `{"Detach":false,"Tty":false}`
	if _, err := fmt.Fprintf(conn, "POST /exec/%s/start HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\n"+
		"Connection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: %d\r\n\r\n%s", created.ID, len(body), body); err != nil {
		return cancelledOr(ctx, err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		if ctx.Err() != nil { // the command may have started
			return c.cancelled(ctx, id, created.ID, argv[0])
		}
		return err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Docker refused to start the command: %s", resp.Status)
	}

	stderr := &tail{max: 2048}
	output := make(chan error, 1)
	go func() { output <- demux(reader, io.Discard, stderr) }()
	_, writeErr := io.Copy(conn, stdin)
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
	readErr := <-output
	if ctx.Err() != nil {
		return c.cancelled(ctx, id, created.ID, argv[0])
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
	if writeErr != nil {
		return fmt.Errorf("could not send all the data: %w", writeErr)
	}
	return readErr
}

// cancelledOr returns why ctx ended if it did: cancelling closes the connection,
// and the error that follows from that says nothing.
func cancelledOr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
