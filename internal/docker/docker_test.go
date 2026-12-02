package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// daemon serves handler on a Unix socket and returns a client of it.
func daemon(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "d.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Close() })
	return New(socket)
}

func TestNotFoundKeepsTheDaemonsReason(t *testing.T) {
	c := daemon(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		what := "No such container: app"
		if strings.HasPrefix(r.URL.Path, "/containers/create") {
			what = "No such image: db:1"
		}
		_, _ = io.WriteString(w, `{"message":"`+what+`"}`)
	})
	ctx := context.Background()
	_, err := c.Inspect(ctx, "app")
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "No such container: app") {
		t.Errorf("inspect: %v", err)
	}
	_, err = c.Create(ctx, Spec{Name: "x", Image: "db:1"})
	if !errors.Is(err, ErrNoImage) || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "No such image: db:1") {
		t.Errorf("create: %v", err)
	}
	if err := c.Exec(ctx, "app", []string{"true"}, nil, io.Discard); !errors.Is(err, ErrNotFound) {
		t.Errorf("exec: %v", err)
	}
	if err := c.Remove(ctx, "app"); err != nil {
		t.Errorf("removing what is gone: %v", err)
	}
}

func frame(stream byte, text string) []byte {
	header := make([]byte, 8)
	header[0] = stream
	binary.BigEndian.PutUint32(header[4:], uint32(len(text)))
	return append(header, text...)
}

func TestDemux(t *testing.T) {
	var out, errs strings.Builder
	all := append(frame(1, "out"), frame(2, "err")...)
	if err := demux(bytes.NewReader(all), &out, &errs); err != nil || out.String() != "out" || errs.String() != "err" {
		t.Fatalf("%q %q %v", out.String(), errs.String(), err)
	}
	for name, cut := range map[string][]byte{"header": all[:len(all)-6], "body": all[:len(all)-1]} {
		if err := demux(bytes.NewReader(cut), io.Discard, io.Discard); err == nil {
			t.Errorf("a cut off %s was not noticed", name)
		}
	}
}

func TestTailKeepsTheEnd(t *testing.T) {
	w := &tail{max: 4}
	for _, s := range []string{"abc", "def"} {
		_, _ = w.Write([]byte(s))
	}
	if string(w.buf) != "cdef" {
		t.Fatalf("%q", w.buf)
	}
}

func TestExecExitState(t *testing.T) {
	for state, want := range map[string]string{
		`{"Running":false,"ExitCode":0}`: "",
		`{"Running":false,"ExitCode":3}`: "status 3: broken",
		`{"Running":true,"ExitCode":0}`:  "exited with status",
	} {
		c := daemon(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/containers/app/exec":
				_, _ = io.WriteString(w, `{"Id":"e1"}`)
			case r.URL.Path == "/exec/e1/start":
				_, _ = w.Write(append(frame(1, "data"), frame(2, "broken\n")...))
			default:
				_, _ = io.WriteString(w, state)
			}
		})
		var out strings.Builder
		err := c.Exec(context.Background(), "app", []string{"dump"}, nil, &out)
		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) || out.String() != "data" {
			t.Errorf("%s: %q %v", state, out.String(), err)
		}
	}
}

func TestStopAndStart(t *testing.T) {
	status := 0
	c := daemon(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
	ctx := context.Background()
	for code, ok := range map[int]bool{204: true, 304: true, 404: false, 500: false} {
		status = code
		for _, err := range []error{c.Start(ctx, "app"), c.Stop(ctx, "app", 1)} {
			if (err == nil) != ok {
				t.Errorf("%d: %v", code, err)
			}
		}
	}
}

func TestInspectNeedsTheExactName(t *testing.T) {
	c := daemon(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"Id":"abc123","Name":"/app","State":{"Running":true},"Config":{"Env":["A=b=c","D"]}}`)
	})
	got, err := c.Inspect(context.Background(), "app")
	if err != nil || !got.Running || got.Env["A"] != "b=c" {
		t.Fatalf("%+v %v", got, err)
	}
	// The daemon also answers to the start of an ID.
	if _, err := c.Inspect(context.Background(), "abc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an ID was taken for a name: %v", err)
	}
}

func TestCreateReturnsTheIDWhenStartFails(t *testing.T) {
	c := daemon(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/containers/create" {
			w.WriteHeader(201)
			_, _ = io.WriteString(w, `{"Id":"new"}`)
			return
		}
		w.WriteHeader(500)
	})
	id, err := c.Create(context.Background(), Spec{Name: "x"})
	if id != "new" || err == nil {
		t.Fatalf("%q %v", id, err)
	}
}

// input serves an exec that takes standard input. command plays the command on
// the upgraded connection; closing it ends the command with the exit code.
func input(t *testing.T, exitCode int, command func(net.Conn, io.Reader)) *Client {
	return daemon(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/app/exec":
			_, _ = io.WriteString(w, `{"Id":"e1"}`)
		case "/exec/e1/start":
			_, _ = io.Copy(io.Discard, r.Body)
			conn, buffered, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			_, _ = io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			command(conn, buffered)
		default:
			fmt.Fprintf(w, `{"Running":false,"ExitCode":%d}`, exitCode)
		}
	})
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("the disk broke") }

func TestExecInput(t *testing.T) {
	ctx := context.Background()
	run := func(c *Client, ctx context.Context, stdin io.Reader) error {
		return c.ExecInput(ctx, "app", []string{"load"}, nil, stdin)
	}

	received := make(chan string, 1)
	c := input(t, 0, func(_ net.Conn, in io.Reader) {
		data, _ := io.ReadAll(in)
		received <- string(data)
	})
	if err := run(c, ctx, strings.NewReader("SELECT 1;")); err != nil {
		t.Fatal(err)
	}
	if got := <-received; got != "SELECT 1;" {
		t.Errorf("received %q", got)
	}

	// The command gives up before it has read everything.
	c = input(t, 1, func(conn net.Conn, _ io.Reader) { _, _ = conn.Write(frame(2, "bad input")) })
	if err := run(c, ctx, strings.NewReader(strings.Repeat("x", 8<<20))); err == nil || !strings.Contains(err.Error(), "status 1") {
		t.Errorf("early exit: %v", err)
	}

	c = input(t, 0, func(_ net.Conn, in io.Reader) { _, _ = io.ReadAll(in) })
	err := run(c, ctx, io.MultiReader(strings.NewReader("half"), failingReader{}))
	if err == nil || !strings.Contains(err.Error(), "the disk broke") {
		t.Errorf("a failing source: %v", err)
	}

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	started := make(chan struct{})
	c = input(t, 0, func(net.Conn, io.Reader) { close(started); <-release })
	cancelled, cancel := context.WithCancel(ctx)
	go func() { <-started; cancel() }()
	if err := run(c, cancelled, strings.NewReader("x")); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// Docker does not stop a command when its caller gives up: the client waits
// for it to end and says when it may still be running.
func TestCancelledExecIsFollowed(t *testing.T) {
	old := execGrace
	execGrace = 600 * time.Millisecond
	t.Cleanup(func() { execGrace = old })
	for _, stillRunning := range []bool{false, true} {
		var inspected atomic.Int32
		started := make(chan struct{})
		c := daemon(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/containers/db/exec":
				_, _ = io.WriteString(w, `{"Id":"e1"}`)
			case "/exec/e1/start":
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				close(started)
				<-r.Context().Done()
			case "/exec/e1/json":
				inspected.Add(1)
				fmt.Fprintf(w, `{"Running":%v,"ExitCode":0}`, stillRunning)
			}
		})
		ctx, cancel := context.WithCancel(context.Background())
		go func() { <-started; cancel() }()
		err := c.Exec(ctx, "db", []string{"pg_dump"}, nil, io.Discard)
		if !errors.Is(err, context.Canceled) || inspected.Load() == 0 {
			t.Fatalf("running %v: %v, %d inspections", stillRunning, err, inspected.Load())
		}
		if may := strings.Contains(fmt.Sprint(err), "may still be running"); may != stillRunning {
			t.Errorf("running %v: %v", stillRunning, err)
		}
	}
}
