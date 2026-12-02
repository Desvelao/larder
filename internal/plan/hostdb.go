package plan

// Database servers that run on the host rather than in a container. The owner
// lists them in a file only the runner reads; plans name them with "server:".
// The file holds socket paths and, through password_file, credentials, so it
// never reaches the panel.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"syscall"

	"go.yaml.in/yaml/v3"

	"server-backup/internal/version"
)

// DefaultHostServersFile is where the runner looks for host database servers.
var DefaultHostServersFile = "/etc/" + version.Slug + "/databases.yaml"

// Host server types, as written in the file.
const (
	HostPostgres = "postgres"
	HostMySQL    = "mysql"
)

const maxHostServers = 20

var (
	hostServerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	osUserPattern     = regexp.MustCompile(`^(?:[a-z_][a-z0-9_-]{0,31}|[0-9]{1,10})$`)
	dbUserPattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]{0,62}$`)
	imagePattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:@-]{0,254}$`)
)

// HostServer is a database server on the host, reached over its Unix socket.
type HostServer struct {
	Name string `json:"name"`
	Type string `json:"type"` // HostPostgres or HostMySQL
	// Socket is the socket folder for Postgres, the socket file for MySQL.
	Socket string `json:"-"`
	// OSUser runs the dump tool as this user (Postgres peer authentication): a
	// name, or a number for a user the runner's container does not know.
	OSUser string `json:"-"`
	// User is the database role; empty uses the tool's default.
	User string `json:"-"`
	// PasswordFile holds the password; empty means none.
	PasswordFile string `json:"-"`
	// TestImage is the image restore tests load the dumps into.
	TestImage string `json:"testImage,omitempty"`
}

// StepType is the dump step type that may use the server.
func (h HostServer) StepType() string {
	if h.Type == HostMySQL {
		return TypeMySQLDump
	}
	return TypePostgresDump
}

// ParseHostServers checks a databases.yaml as strictly as a plan. An empty
// file lists no servers.
func ParseHostServers(data []byte) (map[string]HostServer, []Issue) {
	v := &validator{}
	out := v.hostServers(data)
	return out, v.errors
}

func (v *validator) hostServers(data []byte) map[string]HostServer {
	out := map[string]HostServer{}
	if len(data) > MaxSize {
		v.errf(nil, "the file is larger than %d KiB", MaxSize>>10)
		return out
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if !errors.Is(err, io.EOF) {
			v.errors = append(v.errors, syntaxIssue(err))
		}
		return out
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		v.errf(&extra, "the file must contain exactly one YAML document")
		return out
	}
	if !v.noAliases(&doc) || len(doc.Content) == 0 {
		return out
	}
	root := doc.Content[0]
	top, ok := v.mapping(root, "the file", "servers")
	if !ok {
		return out
	}
	list := v.require(root, top, "the file", "servers")
	if list == nil {
		return out
	}
	if list.Kind != yaml.MappingNode || len(list.Content)/2 > maxHostServers {
		v.errf(list, "servers must be a mapping of at most %d names to servers", maxHostServers)
		return out
	}
	for i := 0; i+1 < len(list.Content); i += 2 {
		key, val := list.Content[i], list.Content[i+1]
		name, ok := v.str(key, "a server name")
		if !ok {
			continue
		}
		if !hostServerPattern.MatchString(name) {
			v.errf(key, "server name %q must use lower-case letters, digits, dashes and underscores", name)
			continue
		}
		if _, dup := out[name]; dup {
			v.errf(key, "two servers are named %q", name)
			continue
		}
		if h, ok := v.hostServer(val, name); ok {
			out[name] = h
		}
	}
	return out
}

func (v *validator) hostServer(n *yaml.Node, name string) (HostServer, bool) {
	h := HostServer{Name: name}
	what := fmt.Sprintf("server %q", name)
	before := len(v.errors)
	m, ok := v.mapping(n, what, "type", "socket", "os_user", "user", "password_file", "test_image")
	if !ok {
		return h, false
	}
	text := func(key string, pattern *regexp.Regexp, rule string) string {
		x := m[key]
		if x == nil {
			return ""
		}
		s, ok := v.str(x, key)
		if ok && pattern != nil && !pattern.MatchString(s) {
			v.errf(x, "%s of %s %s", key, what, rule)
		}
		return s
	}
	absolute := func(key string) string {
		x := m[key]
		if x == nil {
			return ""
		}
		s, ok := v.str(x, key)
		if ok && (!path.IsAbs(s) || path.Clean(s) != s) {
			v.errf(x, "%s of %s must be a full path such as /run/postgresql", key, what)
		}
		return s
	}
	if x := v.require(n, m, what, "type"); x != nil {
		h.Type, _ = v.str(x, "type")
		if h.Type != HostPostgres && h.Type != HostMySQL {
			v.errf(x, "type of %s must be %s or %s", what, HostPostgres, HostMySQL)
		}
	}
	v.require(n, m, what, "socket")
	h.Socket = absolute("socket")
	h.PasswordFile = absolute("password_file")
	h.OSUser = text("os_user", osUserPattern, "must be a user name or number on the server")
	h.User = text("user", dbUserPattern, "must be a database user name")
	h.TestImage = text("test_image", imagePattern, "must be an image name such as postgres:16")
	return h, len(v.errors) == before
}

// LoadHostServers reads the servers file. A missing file lists no servers.
// The file and each password file must belong to root (or the runner's user)
// and must not be writable by others; password files must not be readable by
// them either.
func LoadHostServers(file string) (map[string]HostServer, error) {
	data, err := readOwned(file, 0o022)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]HostServer{}, nil
	}
	if err != nil {
		return nil, err
	}
	servers, issues := ParseHostServers(data)
	if len(issues) > 0 {
		at := ""
		if issues[0].Line > 0 {
			at = fmt.Sprintf(" (line %d)", issues[0].Line)
		}
		return nil, fmt.Errorf("%s%s: %s", file, at, issues[0].Message)
	}
	return servers, nil
}

// HostServerNames lists the servers by name.
func HostServerNames(servers map[string]HostServer) []string {
	names := make([]string, 0, len(servers))
	for n := range servers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// ReadPassword reads a server's password file, without trailing newlines.
func (h HostServer) ReadPassword() (string, error) {
	if h.PasswordFile == "" {
		return "", nil
	}
	data, err := readOwned(h.PasswordFile, 0o077)
	if err != nil {
		return "", err
	}
	if len(data) > 4<<10 {
		return "", fmt.Errorf("%s is too long for a password", h.PasswordFile)
	}
	return string(bytes.TrimRight(data, "\r\n")), nil
}

func modeWord(forbidden fs.FileMode) string {
	if forbidden&0o044 != 0 {
		return "read or change"
	}
	return "change"
}

func modeFix(forbidden fs.FileMode) string {
	if forbidden&0o044 != 0 {
		return "600"
	}
	return "go-w"
}

// readOwned reads a small file that must be a plain file of root or this
// process's user, with none of the bits in forbidden set.
func readOwned(file string, forbidden fs.FileMode) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	lst, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	switch {
	case !lst.Mode().IsRegular():
		return nil, fmt.Errorf("%s must be a plain file, not a link or special file", file)
	case info.Mode().Perm()&forbidden != 0:
		return nil, fmt.Errorf("%s has mode %04o, which lets other users %s it (chmod %s)", file, info.Mode().Perm(), modeWord(forbidden), modeFix(forbidden))
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, fmt.Errorf("cannot tell who owns %s", file)
	}
	if uid := int(st.Uid); uid != 0 && uid != os.Geteuid() {
		return nil, fmt.Errorf("%s belongs to user %d; it must belong to root (chown root)", file, uid)
	}
	return io.ReadAll(io.LimitReader(f, MaxSize+1))
}
