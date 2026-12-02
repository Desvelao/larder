package runnerapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"

	"server-backup/internal/plan"
)

// Client calls the runner over its Unix socket.
type Client struct{ http *http.Client }

// NewClient returns a client for the socket at path.
func NewClient(path string) *Client {
	return &Client{http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
	}}}
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://runner"+path, body)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return &Error{Code: CodeInternal, Message: "the backup runner is not reachable"}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		e := &Error{}
		if json.NewDecoder(resp.Body).Decode(e) != nil || e.Message == "" {
			e = &Error{Code: CodeInternal, Message: "runner error: " + resp.Status}
		}
		return e
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) Status(ctx context.Context) (s Status, err error) {
	err = c.call(ctx, "GET", "/v1/status", nil, &s)
	return
}

func (c *Client) Trust(ctx context.Context, r TrustRequest) error {
	return c.call(ctx, "POST", "/v1/drives/trust", r, nil)
}

func (c *Client) RemoveDrive(ctx context.Context, name string) error {
	return c.call(ctx, "POST", "/v1/drives/remove", NameRequest{Name: name}, nil)
}

func (c *Client) RenameDrive(ctx context.Context, name, newName string) error {
	return c.call(ctx, "POST", "/v1/drives/rename", NameRequest{Name: name, NewName: newName}, nil)
}

func (c *Client) SetDrive(ctx context.Context, r DriveSettings) error {
	return c.call(ctx, "POST", "/v1/drives/settings", r, nil)
}

func (c *Client) Validate(ctx context.Context, yaml string) (r plan.Result, err error) {
	err = c.call(ctx, "POST", "/v1/validate", ValidateRequest{YAML: yaml}, &r)
	return
}

func (c *Client) Render(ctx context.Context, q RenderRequest) (r RenderResult, err error) {
	err = c.call(ctx, "POST", "/v1/render", q, &r)
	return
}

func (c *Client) StepTypes(ctx context.Context) (out StepTypes, err error) {
	err = c.call(ctx, "GET", "/v1/step-types", nil, &out)
	return
}

func (c *Client) Health(ctx context.Context) (h Health, err error) {
	err = c.call(ctx, "GET", "/v1/health", nil, &h)
	return
}

func (c *Client) ValidateDumps(ctx context.Context, yaml string) (r plan.DumpsResult, err error) {
	err = c.call(ctx, "POST", "/v1/dumps/validate", ValidateRequest{YAML: yaml}, &r)
	return
}

func (c *Client) RunDump(ctx context.Context, name string) error {
	return c.call(ctx, "POST", "/v1/dumps/run", DumpRequest{Name: name}, nil)
}

func (c *Client) Candidates(ctx context.Context) (out []Candidate, err error) {
	err = c.call(ctx, "GET", "/v1/drives/candidates", nil, &out)
	return
}

func (c *Client) FormatDrive(ctx context.Context, r FormatRequest) (out Formatted, err error) {
	err = c.call(ctx, "POST", "/v1/drives/format", r, &out)
	return
}

func (c *Client) TrustEncrypted(ctx context.Context, r TrustEncryptedRequest) error {
	return c.call(ctx, "POST", "/v1/drives/trust-encrypted", r, nil)
}

func (c *Client) Unlock(ctx context.Context, r UnlockRequest) error {
	return c.call(ctx, "POST", "/v1/drives/unlock", r, nil)
}

func (c *Client) ExportDrives(ctx context.Context) (out DriveConfig, err error) {
	err = c.call(ctx, "GET", "/v1/config/drives", nil, &out)
	return
}

func (c *Client) ImportDrives(ctx context.Context, r ImportDrivesRequest) (out []ImportItem, err error) {
	err = c.call(ctx, "POST", "/v1/config/drives", r, &out)
	return
}

func (c *Client) Estimate(ctx context.Context, r PlanRequest) (e Estimate, err error) {
	err = c.call(ctx, "POST", "/v1/estimate", r, &e)
	return
}

func (c *Client) Start(ctx context.Context, r PlanRequest) (run Run, err error) {
	err = c.call(ctx, "POST", "/v1/start", r, &run)
	return
}

func (c *Client) Stop(ctx context.Context) error {
	return c.call(ctx, "POST", "/v1/stop", struct{}{}, nil)
}

func (c *Client) Eject(ctx context.Context, uuid string) error {
	return c.call(ctx, "POST", "/v1/eject", EjectRequest{UUID: uuid}, nil)
}

func (c *Client) Runs(ctx context.Context) (runs []Run, err error) {
	err = c.call(ctx, "GET", "/v1/runs", nil, &runs)
	return
}

func (c *Client) Run(ctx context.Context, id string) (run Run, err error) {
	err = c.call(ctx, "GET", "/v1/runs/"+url.PathEscape(id), nil, &run)
	return
}

func (c *Client) Browse(ctx context.Context, uuid, path string) (l Listing, err error) {
	q := url.Values{"uuid": {uuid}, "path": {path}}
	err = c.call(ctx, "GET", "/v1/browse?"+q.Encode(), nil, &l)
	return
}

func (c *Client) Restore(ctx context.Context, r RestoreRequest) (j Job, err error) {
	err = c.call(ctx, "POST", "/v1/restore", r, &j)
	return
}

func (c *Client) RestoreTest(ctx context.Context, r RestoreTestRequest) (j Job, err error) {
	err = c.call(ctx, "POST", "/v1/restore-test", r, &j)
	return
}

func (c *Client) Jobs(ctx context.Context) (jobs []Job, err error) {
	err = c.call(ctx, "GET", "/v1/jobs", nil, &jobs)
	return
}

func (c *Client) JobLog(ctx context.Context, id string, offset int64) (chunk LogChunk, err error) {
	err = c.call(ctx, "GET", "/v1/jobs/"+url.PathEscape(id)+"/log?offset="+strconv.FormatInt(offset, 10), nil, &chunk)
	return
}

func (c *Client) Log(ctx context.Context, id string, offset int64) (chunk LogChunk, err error) {
	err = c.call(ctx, "GET", "/v1/runs/"+url.PathEscape(id)+"/log?offset="+strconv.FormatInt(offset, 10), nil, &chunk)
	return
}
