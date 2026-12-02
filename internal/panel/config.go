package panel

// Export and import of the server's configuration: plans, templates, the dump
// schedule, trusted drives and their stored keys, allowed networks and users.
// The file is always encrypted with a passphrase.

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/version"
)

const (
	bundleMagic   = "SBCFG1\n"
	saltSize      = 16
	minPassphrase = 12
	maxBundle     = 4 << 20
	maxUnpacked   = 32 << 20
)

type bundleUser struct {
	Name string `json:"name"`
	Role string `json:"role"`
	Hash string `json:"passwordHash"`
}

type bundle struct {
	Version   int                   `json:"version"`
	Created   time.Time             `json:"created"`
	Plans     map[string]string     `json:"plans"`
	Templates map[string]string     `json:"templates"`
	Dumps     string                `json:"dumps,omitempty"`
	Subnets   string                `json:"subnets"`
	Users     []bundleUser          `json:"users"`
	Drives    runnerapi.DriveConfig `json:"drives"`
}

func bundleCipher(passphrase string, salt []byte) (cipher.AEAD, error) {
	key := argon2.IDKey([]byte(passphrase), salt, defaultParams.time, defaultParams.memory, defaultParams.threads, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// seal encrypts a bundle: magic, salt, nonce, then AES-256-GCM over the
// compressed content, which also authenticates the header.
func seal(b bundle, passphrase string) ([]byte, error) {
	var plain bytes.Buffer
	zw := gzip.NewWriter(&plain)
	if err := json.NewEncoder(zw).Encode(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	random := make([]byte, saltSize+12)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	salt, nonce := random[:saltSize], random[saltSize:]
	aead, err := bundleCipher(passphrase, salt)
	if err != nil {
		return nil, err
	}
	header := append([]byte(bundleMagic), random...)
	return aead.Seal(slices.Clone(header), nonce, plain.Bytes(), header), nil
}

var errBadBundle = badRequest("the passphrase is wrong, or the file is damaged or not a configuration export")

func open(data []byte, passphrase string) (bundle, error) {
	var b bundle
	head := len(bundleMagic) + saltSize + 12
	if len(data) < head || len(data) > maxBundle || string(data[:len(bundleMagic)]) != bundleMagic {
		return b, errBadBundle
	}
	header := data[:head]
	aead, err := bundleCipher(passphrase, header[len(bundleMagic):len(bundleMagic)+saltSize])
	if err != nil {
		return b, err
	}
	plain, err := aead.Open(nil, header[head-12:], data[head:], header)
	if err != nil {
		return b, errBadBundle
	}
	zr, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		return b, errBadBundle
	}
	if err := json.NewDecoder(io.LimitReader(zr, maxUnpacked)).Decode(&b); err != nil {
		return b, errBadBundle
	}
	if b.Version != 1 {
		return b, badRequest("this export was made by a newer version of the panel")
	}
	return b, nil
}

// yamlFiles reads every plan-like file of a folder.
func yamlFiles(dir string) (map[string]string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, m := range matches {
		id := strings.TrimSuffix(filepath.Base(m), ".yaml")
		if !plan.IDPattern.MatchString(id) {
			continue
		}
		data, err := os.ReadFile(m)
		if err != nil {
			return nil, err
		}
		out[id] = string(data)
	}
	return out, nil
}

func (s *Server) collect(r *http.Request) (bundle, error) {
	b := bundle{Version: 1, Created: time.Now()}
	var err error
	if b.Plans, err = yamlFiles(s.cfg.PlansDir); err != nil {
		return b, err
	}
	if b.Templates, err = yamlFiles(s.cfg.TemplatesDir); err != nil {
		return b, err
	}
	data, err := os.ReadFile(filepath.Join(s.cfg.SchedulesDir, dumpsID+".yaml"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return b, err
	}
	b.Dumps = string(data)
	var nets []string
	for _, p := range s.subnets() {
		nets = append(nets, p.String())
	}
	b.Subnets = strings.Join(nets, ",")
	users, err := s.store.Users()
	if err != nil {
		return b, err
	}
	for _, u := range users {
		full, err := s.store.UserByID(u.ID)
		if err != nil {
			return b, err
		}
		b.Users = append(b.Users, bundleUser{full.Name, full.Role, full.hash})
	}
	b.Drives, err = s.runner.ExportDrives(r.Context())
	return b, err
}

// importCheck validates a file before import. It returns a note for the item,
// and false if the file must not be imported.
type importCheck func(content string) (note string, ok bool)

// judge splits validation errors: about what the file says, which keep it out,
// or about this server (a missing folder or container, a drive the same import
// brings), which only add a note.
func judge(issues []plan.Issue, drives []string) (string, bool) {
	var hard, soft []string
	for _, i := range issues {
		text := i.Message
		if i.Line > 0 {
			text = fmt.Sprintf("line %d: %s", i.Line, i.Message)
		}
		switch {
		case importedDrive(i.Message, drives):
		case envIssue(i.Message):
			soft = append(soft, text)
		default:
			hard = append(hard, text)
		}
	}
	switch {
	case len(hard) > 0:
		return "not valid: " + issueList(hard), false
	case len(soft) > 0:
		return "check on this server: " + issueList(soft), true
	}
	return "", true
}

func issueList(list []string) string {
	if len(list) > 3 {
		return strings.Join(list[:3], "; ") + fmt.Sprintf("; and %d more", len(list)-3)
	}
	return strings.Join(list, "; ")
}

// importedDrive reports an untrusted drive that the import brings along.
func importedDrive(m string, drives []string) bool {
	name, ok := strings.CutSuffix(m, " is not a trusted device")
	if !ok {
		return false
	}
	unquoted, err := strconv.Unquote(strings.TrimPrefix(name, "drive "))
	return err == nil && slices.Contains(drives, unquoted)
}

// envIssue reports something missing on this server rather than wrong in the file.
func envIssue(m string) bool {
	return strings.HasPrefix(m, "source ") && strings.HasSuffix(m, " does not exist") ||
		strings.HasPrefix(m, "container ") && strings.HasSuffix(m, " does not exist")
}

// importFile adds or replaces one file, keeping the replaced version.
func (s *Server) importFile(kind, dir, id, content string, apply bool, check importCheck) runnerapi.ImportItem {
	item := runnerapi.ImportItem{Kind: kind, Name: id, Action: runnerapi.ImportAdd}
	skip := func(note string) runnerapi.ImportItem {
		item.Action, item.Note = runnerapi.ImportSkip, note
		return item
	}
	if !plan.IDPattern.MatchString(id) || len(content) > plan.MaxSize {
		return skip("invalid name or too large")
	}
	hash := ""
	old, err := os.ReadFile(filepath.Join(dir, id+".yaml"))
	switch {
	case err == nil && string(old) == content:
		item.Action = runnerapi.ImportSame
		return item
	case err == nil:
		item.Action, hash = runnerapi.ImportReplace, contentHash(old)
	case !errors.Is(err, fs.ErrNotExist):
		return skip("cannot read the existing file")
	}
	note, ok := check(content)
	if !ok {
		return skip(note)
	}
	item.Note = note
	if apply {
		if err := s.writeVersioned(dir, id, kind, content, hash); err != nil {
			return skip(publicMessage(err))
		}
	}
	return item
}

// restore applies a bundle, or with apply false only reports what it would do.
// Nothing is removed.
func (s *Server) restore(r *http.Request, who Session, b bundle, apply bool) ([]runnerapi.ImportItem, error) {
	// The runner goes first: if it refuses, nothing has changed yet.
	items, err := s.runner.ImportDrives(r.Context(), runnerapi.ImportDrivesRequest{Config: b.Drives, Apply: apply})
	if err != nil {
		return nil, err
	}
	// Plans may name drives this same import is about to trust.
	var drives []string
	for _, d := range b.Drives.Drives {
		drives = append(drives, d.Name)
	}
	var checkErr error
	validate := func(fn func(string) ([]plan.Issue, bool, error)) importCheck {
		return func(content string) (string, bool) {
			issues, valid, err := fn(content)
			if err != nil {
				checkErr = err
				return "cannot be checked", false
			}
			if valid {
				return "", true
			}
			if len(issues) == 0 {
				return "not valid", false
			}
			return judge(issues, drives)
		}
	}
	checks := map[string]importCheck{
		"plan": validate(func(y string) ([]plan.Issue, bool, error) {
			res, err := s.runner.Validate(r.Context(), y)
			return res.Errors, res.Valid, err
		}),
		"template": validate(func(y string) ([]plan.Issue, bool, error) {
			res := plan.ParseTemplate([]byte(y))
			return res.Errors, res.Valid, nil
		}),
		"schedule": validate(func(y string) ([]plan.Issue, bool, error) {
			res, err := s.runner.ValidateDumps(r.Context(), y)
			return res.Errors, res.Valid, err
		}),
	}
	files := func(kind, dir string, content map[string]string) {
		ids := make([]string, 0, len(content))
		for id := range content {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			item := s.importFile(kind, dir, id, content[id], apply, checks[kind])
			if apply && (item.Action == runnerapi.ImportAdd || item.Action == runnerapi.ImportReplace) {
				key := id
				switch kind {
				case "template":
					key = saveKey(id)
				case "schedule":
					key = "schedule:" + id
				}
				if err := s.store.NotePlanSave(key, who.User); err != nil {
					item.Note = strings.TrimPrefix(item.Note+"; saved, but not noted in the history", "; ")
				}
			}
			items = append(items, item)
		}
	}
	files("plan", s.cfg.PlansDir, b.Plans)
	files("template", s.cfg.TemplatesDir, b.Templates)
	if b.Dumps != "" {
		files("schedule", s.cfg.SchedulesDir, map[string]string{dumpsID: b.Dumps})
	}
	if checkErr != nil {
		return nil, checkErr
	}
	for _, u := range b.Users {
		item := runnerapi.ImportItem{Kind: "user", Name: u.Name, Action: runnerapi.ImportAdd}
		_, err := s.store.UserByName(u.Name)
		switch {
		case err == nil:
			item.Action, item.Note = runnerapi.ImportSkip, "this user exists and keeps their password and role"
		case !errors.Is(err, errNotFound):
			return nil, err
		case !usernamePattern.MatchString(u.Name) || !validRole(u.Role) || !strings.HasPrefix(u.Hash, "$argon2id$"):
			item.Action, item.Note = runnerapi.ImportSkip, "invalid entry"
		case apply:
			if err := s.store.CreateUser(u.Name, u.Hash, u.Role); err != nil {
				return nil, err
			}
		}
		items = append(items, item)
	}
	if b.Subnets != "" {
		item := runnerapi.ImportItem{Kind: "networks", Name: b.Subnets, Action: runnerapi.ImportReplace}
		var current []string
		for _, p := range s.subnets() {
			current = append(current, p.String())
		}
		nets, err := privateSubnets(b.Subnets)
		switch {
		case err != nil:
			item.Action, item.Note = runnerapi.ImportSkip, err.Error()
		case strings.Join(current, ",") == b.Subnets:
			item.Action = runnerapi.ImportSame
		case !allowed(clientIP(r), nets):
			item.Action, item.Note = runnerapi.ImportSkip, "applying it would lock you out"
		case apply:
			if err := s.store.SetSetting("lan_subnets", b.Subnets); err != nil {
				return nil, err
			}
		}
		items = append(items, item)
	}
	return items, nil
}

func (s *Server) configRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/config/export", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			Password   string `json:"password"`
			Passphrase string `json:"passphrase"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		if len([]rune(q.Passphrase)) < minPassphrase {
			return nil, badRequest("use a passphrase of at least 12 characters")
		}
		b, err := s.collect(r)
		if err != nil {
			return nil, err
		}
		s.hashing <- struct{}{}
		data, err := seal(b, q.Passphrase)
		<-s.hashing
		if err != nil {
			return nil, err
		}
		if len(data) > maxBundle {
			return nil, badRequest("the configuration is too large to export")
		}
		return map[string]any{"name": version.Slug + "-config-" + b.Created.Format("20060102-1504") + "." + version.Slug + "cfg", "file": data}, nil
	}))
	read := func(apply bool) authedFunc {
		return func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
			var q struct {
				File       []byte `json:"file"`
				Passphrase string `json:"passphrase"`
				Password   string `json:"password"`
			}
			if err := decodeUpTo(w, r, &q, 2*maxBundle); err != nil {
				return nil, err
			}
			if apply {
				if err := s.confirm(r, who, q.Password); err != nil {
					return nil, err
				}
			}
			s.hashing <- struct{}{}
			b, err := open(q.File, q.Passphrase)
			<-s.hashing
			if err != nil {
				return nil, err
			}
			items, err := s.restore(r, who, b, apply)
			if err != nil {
				return nil, err
			}
			if apply {
				changed := 0
				for _, i := range items {
					if i.Action == runnerapi.ImportAdd || i.Action == runnerapi.ImportReplace {
						changed++
					}
				}
				note(r, "export of "+b.Created.Format("2006-01-02 15:04"), counted(changed, "item")+" imported")
			}
			return map[string]any{"created": b.Created, "items": items}, nil
		}
	}
	mux.HandleFunc("POST /api/config/preview", s.authed(read(false)))
	mux.HandleFunc("POST /api/config/import", s.authed(read(true)))
}
