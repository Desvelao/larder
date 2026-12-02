package docker

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Stop stops a container, giving it grace seconds before it is killed.
// Stopping a stopped container is not an error.
func (c *Client) Stop(ctx context.Context, id string, grace int) error {
	return c.lifecycle(ctx, "/containers/"+url.PathEscape(id)+"/stop?t="+strconv.Itoa(grace))
}

// Start starts a container. Starting a running container is not an error.
func (c *Client) Start(ctx context.Context, id string) error {
	return c.lifecycle(ctx, "/containers/"+url.PathEscape(id)+"/start")
}

func (c *Client) lifecycle(ctx context.Context, path string) error {
	resp, err := c.send(ctx, http.MethodPost, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// 304: the container already is in the wanted state.
	if resp.StatusCode == http.StatusNotModified {
		return nil
	}
	if err := check(resp); err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

// Summary is a container as listed.
type Summary struct {
	Name, Image, State, Status string
}

// List describes every container, running or not.
func (c *Client) List(ctx context.Context) ([]Summary, error) {
	var raw []struct {
		Names                []string
		Image, State, Status string
	}
	if err := c.json(ctx, http.MethodGet, "/containers/json?all=true", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Summary, len(raw))
	for i, x := range raw {
		out[i] = Summary{Image: x.Image, State: x.State, Status: x.Status}
		if len(x.Names) > 0 {
			out[i].Name = strings.TrimPrefix(x.Names[0], "/")
		}
	}
	slices.SortFunc(out, func(a, b Summary) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
