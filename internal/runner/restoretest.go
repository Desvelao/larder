package runner

// A restore test proves a backup is usable: a random sample of files is
// restored and compared, and the newest dump of every database is loaded into
// a throwaway database server.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"server-backup/internal/docker"
	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/version"
)

const (
	defaultSample = 50
	maxSample     = 1000
)

// RestoreTest checks that a plan's backup on a drive can be restored.
func (e *Engine) RestoreTest(ctx context.Context, req runnerapi.RestoreTestRequest) (*runnerapi.Job, error) {
	if req.SampleFiles == 0 {
		req.SampleFiles = defaultSample
	}
	if req.SampleFiles < 1 || req.SampleFiles > maxSample {
		return nil, apiErr(runnerapi.CodeBadRequest, "sample between 1 and %d files", maxSample)
	}
	res, err := e.loadPlan(ctx, req.Plan)
	if err != nil {
		return nil, err
	}
	// A restore test must stay possible after a disaster, when a source folder
	// or container of the plan may be gone. Only the plan's structure counts.
	if res.Plan == nil || len(res.Plan.Steps) == 0 {
		return nil, &runnerapi.Error{Code: runnerapi.CodeInvalidPlan, Message: "the plan cannot be read", Issues: res.Errors}
	}
	p := res.Plan
	job := runnerapi.Job{Kind: runnerapi.JobRestoreTest, DriveUUID: req.UUID, PlanID: req.Plan, StartedBy: req.StartedBy}
	target, err := e.trustedDrive(ctx, req.UUID)
	if err != nil {
		return nil, err
	}
	if !contains(p.Target.TrustedDrives, target.Name) {
		return nil, apiErr(runnerapi.CodeDriveNotInPlan, "plan %q does not write to drive %s", p.Name, target.Name)
	}
	if !res.Valid && !onlyEnvironment(p, res) {
		return nil, &runnerapi.Error{Code: runnerapi.CodeInvalidPlan, Message: "the plan is not valid", Issues: res.Errors}
	}
	return e.startJob(ctx, job, func(drive.Drive) (jobWork, error) {
		return func(ctx context.Context, a *activeJob, d drive.Drive) error {
			return e.restoreTest(ctx, a, d, p, req.SampleFiles)
		}, nil
	})
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// onlyEnvironment reports whether every error is about something missing on
// this machine, not about what the plan says.
func onlyEnvironment(p *plan.Plan, res plan.Result) bool {
	for _, issue := range res.Errors {
		m := issue.Message
		missing := strings.HasPrefix(m, "source ") && strings.HasSuffix(m, "does not exist") ||
			strings.HasPrefix(m, "container ") && strings.HasSuffix(m, "does not exist")
		if !missing {
			return false
		}
	}
	return true
}

func (e *Engine) restoreTest(ctx context.Context, a *activeJob, d drive.Drive, p *plan.Plan, sample int) error {
	root, err := e.restoreRoot()
	if err != nil {
		return err
	}
	tmp := filepath.Join(root, testDirPrefix+a.job.ID)
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return err
	}
	// tmp was created just above and only this test writes into it.
	defer func() {
		if err := os.RemoveAll(tmp); err != nil {
			a.logf("could not remove %s: %v", tmp, err)
		}
	}()

	// Custom file steps are checked against their checksum only; custom
	// folder steps look after their own files, which the test cannot judge.
	var copies, databases, custom, skipped []plan.Step
	for _, s := range p.Steps {
		switch {
		case s.Type == plan.TypeCopy:
			copies = append(copies, s)
		case plan.IsDump(s.Type):
			databases = append(databases, s)
		case s.Kind == plan.KindFile:
			custom = append(custom, s)
		case s.Kind == plan.KindFolder:
			skipped = append(skipped, s)
		}
	}
	total := len(copies) + len(databases) + len(custom)
	if total == 0 {
		if len(skipped) > 0 {
			return errors.New("this plan has nothing the restore test can check: the files of custom folder steps are not tested")
		}
		return errors.New("this plan has nothing that can be restored")
	}
	for _, s := range skipped {
		a.logf("SKIP %s: custom folder steps are not tested", s.Name)
		e.updateJob(a, func(j *runnerapi.Job) {
			j.Items = append(j.Items, runnerapi.JobItem{Name: s.Name, Kind: "files", Passed: true, Skipped: true,
				Detail: "not tested: this step type looks after its own folder; check it by hand"})
		})
	}
	perStep := (sample + max(len(copies), 1) - 1) / max(len(copies), 1)
	a.logf("Restore test of plan %q on drive %s: up to %d files per folder, %d database(s) and %d custom file(s)", p.Name, a.job.DriveName, perStep, len(databases), len(custom))

	for i, s := range slices.Concat(copies, databases, custom) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		e.updateJob(a, func(j *runnerapi.Job) { j.CurrentFile = s.Name })
		item := runnerapi.JobItem{Name: s.Name, Kind: "database"}
		var detail string
		dir, exists, err := driveDir(d.MountPoint, false, copyDest(p, s)...)
		if err == nil && exists && s.Snapshot {
			dir, exists = latestSnapshot(dir)
		}
		if err == nil {
			switch {
			case s.Type == plan.TypeCopy:
				item.Kind = "files"
				detail, err = e.testFiles(ctx, a, d, s, dir, exists, tmp, perStep)
			case !exists:
				err = errors.New("there is no dump on the drive; run a backup first")
			case s.Kind == plan.KindFile:
				item.Kind = "file"
				detail, err = testArtifact(ctx, s, dir)
			default:
				detail, err = e.testDatabase(ctx, a, s, dir, tmp, i)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && !e.present(ctx, d) {
			return errUnplugged
		}
		item.Passed, item.Detail = err == nil, detail
		if err != nil {
			item.Detail = err.Error()
		}
		a.logf("%s %s: %s", map[bool]string{true: "PASS", false: "FAIL"}[item.Passed], s.Name, item.Detail)
		e.updateJob(a, func(j *runnerapi.Job) {
			j.Items = append(j.Items, item)
			j.Percent = 100 * float64(i+1) / float64(total)
		})
	}
	return nil
}

// sampleFiles picks up to n random regular files below dir (reservoir sample).
func sampleFiles(ctx context.Context, dir string, n int) (picked []string, seen int, err error) {
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == partialDir || d.Name() == plan.ReservedDir) {
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		seen++
		if len(picked) < n {
			picked = append(picked, path)
		} else if i := mrand.IntN(seen); i < n {
			picked[i] = path
		}
		return nil
	})
	return picked, seen, err
}

func hasFiles(dir string) bool {
	found := errors.New("found")
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			return found
		}
		return nil
	})
	return errors.Is(err, found)
}

// restoreFile copies one file off the drive, reading it from the disk itself.
func restoreFile(ctx context.Context, source, dest string) (string, error) {
	in, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer in.Close()
	dropCache(in)
	out, err := createNew(dest)
	if err != nil {
		return "", err
	}
	h := newHash()
	_, err = io.Copy(io.MultiWriter(out, h), &ctxReader{ctx, in})
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	written, _, err := hashFile(ctx, dest, false)
	if err == nil && written != hexSum(h.Sum(nil)) {
		err = errors.New("the restored copy differs from what was read")
	}
	return written, err
}

func (e *Engine) testFiles(ctx context.Context, a *activeJob, d drive.Drive, s plan.Step, dir string, exists bool, tmp string, n int) (string, error) {
	var picked []string
	if exists {
		var err error
		if picked, _, err = sampleFiles(ctx, dir, n); err != nil {
			return "", fmt.Errorf("cannot read the drive: %w", err)
		}
	}
	if len(picked) == 0 {
		if src, err := plan.ResolveSourceIn(e.sourceRoots(), s.Source, false); err != nil || hasFiles(src) {
			return "", errors.New("no files on the drive for this step; run a backup first")
		}
		return "nothing to restore: the folder is empty", nil
	}
	var identical, changed int
	var bad []string
	for i, file := range picked {
		rel := strings.TrimPrefix(file, dir+"/")
		info, err := os.Lstat(file)
		if err != nil {
			return "", err
		}
		if free, err := freeSpace(tmp); err != nil || uint64(info.Size()) > free {
			return "", fmt.Errorf("not enough space on the server to restore %s", rel)
		}
		dest := filepath.Join(tmp, "file-"+strconv.Itoa(i))
		sum, err := restoreFile(ctx, file, dest)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if rerr := os.Remove(dest); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			return "", rerr
		}
		if err != nil {
			a.logf("cannot restore %s: %v", rel, err)
			bad = append(bad, rel)
			continue
		}
		// Compare with the original only if it is still the version backed up.
		original := filepath.Join(s.Source, rel)
		orig, err := os.Stat(original)
		if err != nil || !sameVersion(orig, info) {
			changed++
			continue
		}
		want, _, err := hashFile(ctx, original, false)
		if err != nil {
			return "", fmt.Errorf("cannot read the original %s: %w", original, err)
		}
		if want != sum {
			a.logf("restored %s differs from the original", rel)
			bad = append(bad, rel)
			continue
		}
		identical++
	}
	if len(bad) > 0 {
		return "", fmt.Errorf("%d of %d sampled files could not be restored correctly, for example %s", len(bad), len(picked), bad[0])
	}
	detail := fmt.Sprintf("%d file(s) restored, %d identical to the originals", len(picked), identical)
	if changed > 0 {
		detail += fmt.Sprintf(", %d readable (original changed or removed since)", changed)
	}
	return detail, nil
}

// checkSum compares a dump with the checksum file written next to it.
func checkSum(ctx context.Context, file string) error {
	want, err := os.ReadFile(file + ".sha256")
	if err != nil {
		return fmt.Errorf("no checksum file for %s", filepath.Base(file))
	}
	got, _, err := hashFile(ctx, file, true)
	if err != nil {
		return err
	}
	if fields := strings.Fields(string(want)); len(fields) == 0 || fields[0] != got {
		return fmt.Errorf("%s does not match its checksum: the file is damaged", filepath.Base(file))
	}
	return nil
}

// testArtifact checks the newest file of a custom file step against its
// checksum. What is inside is up to the step type, so it is not loaded.
func testArtifact(ctx context.Context, s plan.Step, dir string) (string, error) {
	base, ext := plan.ArtifactName(s)
	file, ok := newestArtifact(dir, base, ext)
	if !ok {
		return "", errors.New("there is no file on the drive for this step; run a backup first")
	}
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", filepath.Base(file))
	}
	if err := checkSum(ctx, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s matches its checksum; its contents were not loaded", filepath.Base(file)), nil
}

func (e *Engine) testDatabase(ctx context.Context, a *activeJob, s plan.Step, dir, tmp string, n int) (string, error) {
	base, ext := plan.ArtifactName(s)
	file, ok := newestArtifact(dir, base, ext)
	if !ok {
		return "", errors.New("there is no dump on the drive; run a backup first")
	}
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", filepath.Base(file))
	}
	if err := checkSum(ctx, file); err != nil {
		return "", err
	}
	a.logf("%s: testing %s", s.Name, filepath.Base(file))
	var tables int
	var err error
	if s.Type == plan.TypeSQLiteSnapshot {
		tables, err = testSQLite(ctx, file, filepath.Join(tmp, "db-"+strconv.Itoa(n)))
	} else {
		if s.Server != "" {
			h, herr := e.hostServer(s.Server)
			if herr != nil {
				return "", herr
			}
			if h.TestImage == "" {
				if err := checkDumpComplete(file, dumpMarker(s.Type)); err != nil {
					return "", err
				}
				return fmt.Sprintf("%s matches its checksum and is complete; it was not loaded, as server %q has no test_image", filepath.Base(file), s.Server), nil
			}
		}
		tables, err = e.testServerDump(ctx, a, s, file, n)
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s restored: %d table(s)", filepath.Base(file), tables), nil
}

func testSQLite(ctx context.Context, file, dest string) (int, error) {
	if _, err := restoreFile(ctx, file, dest); err != nil {
		return 0, err
	}
	defer os.Remove(dest)
	if err := checkSQLite(ctx, dest); err != nil {
		return 0, err
	}
	db, err := sql.Open("sqlite", sqliteURI(dest, "mode=ro&immutable=1"))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var tables int
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table'").Scan(&tables)
	return tables, err
}

// scratch describes how to run and load a throwaway database server.
type scratch struct {
	env     []string // of the new container
	client  []string // environment of commands run inside it
	ready   []string
	load    []string
	count   []string
	prepare func(io.Reader) (io.Reader, error)
	// roles creates the roles a dump needs; nil if it needs none made.
	roles []string
}

// searchPath rewrites the line near the top of a pg_dump that empties the
// search path; functions that rely on "public" would otherwise fail to load.
func searchPath(r io.Reader) (io.Reader, error) {
	head := make([]byte, 64<<10)
	n, err := io.ReadFull(r, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	fixed := bytes.Replace(head[:n],
		[]byte("SELECT pg_catalog.set_config('search_path', '', false);"),
		[]byte("SELECT pg_catalog.set_config('search_path', 'public, pg_catalog', false);"), 1)
	return io.MultiReader(bytes.NewReader(fixed), r), nil
}

func (e *Engine) scratchFor(ctx context.Context, s plan.Step, source docker.Container, password string) scratch {
	if s.Type == plan.TypePostgresDump {
		// Only the user name is needed; a secret that cannot be read leaves the default.
		if c, err := e.withSecrets(ctx, source); err == nil {
			source = c
		}
		user := firstEnv(source, "postgres", "POSTGRES_USER")
		psql := []string{"psql", "--username=" + user, "--no-password", "--dbname=" + s.Database}
		return scratch{
			env:    []string{"POSTGRES_USER=" + user, "POSTGRES_PASSWORD=" + password, "POSTGRES_DB=" + s.Database},
			client: []string{"PGPASSWORD=" + password},
			// Over TCP: the server used while initialising does not listen there.
			ready: []string{"pg_isready", "--host=127.0.0.1", "--username=" + user, "--dbname=" + s.Database},
			load:  append(psql[:len(psql):len(psql)], "--quiet", "--single-transaction", "--set=ON_ERROR_STOP=1"),
			count: append(psql[:len(psql):len(psql)], "--tuples-only", "--no-align",
				"--command=SELECT count(*) FROM information_schema.tables WHERE table_schema NOT IN ('pg_catalog','information_schema')"),
			prepare: searchPath,
			roles:   append(psql[:len(psql):len(psql)], "--quiet"),
		}
	}
	client := "mariadb"
	if source.ID == "" {
		// A host server's test image, which is not running yet.
		if strings.Contains(source.Image, "mysql") {
			client = "mysql"
		}
	} else if err := e.docker.Exec(ctx, source.ID, []string{client, "--version"}, nil, io.Discard); err != nil {
		client = "mysql"
	}
	run := []string{client, "--user=root"}
	return scratch{
		env:    []string{"MARIADB_ROOT_PASSWORD=" + password, "MYSQL_ROOT_PASSWORD=" + password},
		client: []string{"MYSQL_PWD=" + password},
		ready:  []string{client, "--user=root", "--protocol=tcp", "--host=127.0.0.1", "--execute=SELECT 1"},
		load:   run,
		// The database name matched a strict pattern during validation.
		count: append(run[:len(run):len(run)], "--skip-column-names", "--batch",
			"--execute=SELECT count(*) FROM information_schema.tables WHERE table_schema = '"+s.Database+"'"),
		prepare: func(r io.Reader) (io.Reader, error) { return r, nil },
	}
}

// testSource is the container a scratch database copies: the database's own,
// or for a host server one that stands for its test_image.
func (e *Engine) testSource(ctx context.Context, s plan.Step) (docker.Container, error) {
	if s.Server != "" {
		h, err := e.hostServer(s.Server)
		return docker.Container{Image: h.TestImage, Env: map[string]string{}}, err
	}
	source, err := e.docker.Inspect(ctx, s.Container)
	if errors.Is(err, docker.ErrNotFound) {
		return source, fmt.Errorf("container %q is needed to know which database image to test with", s.Container)
	}
	return source, err
}

// testServerDump loads a dump into a new server made from the same image as
// the original, without network or volumes of its own, and removes it again.
func (e *Engine) testServerDump(ctx context.Context, a *activeJob, s plan.Step, file string, n int) (int, error) {
	source, err := e.testSource(ctx, s)
	if err != nil {
		return 0, err
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return 0, err
	}
	sc := e.scratchFor(ctx, s, source, fmt.Sprintf("%x", random))
	name := fmt.Sprintf("%s-restore-test-%s-%d", version.Slug, a.job.ID, n)
	a.logf("%s: starting scratch container %s", s.Name, name)
	id, err := e.docker.Create(ctx, docker.Spec{Name: name, Image: source.Image, Cmd: source.Cmd, Env: sc.env,
		Labels: map[string]string{scratchLabel: a.job.ID}})
	if id != "" {
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := e.docker.Remove(cleanup, id); err != nil {
				a.logf("could not remove the scratch container %s: %v", name, err)
			}
		}()
	}
	if err != nil {
		return 0, fmt.Errorf("cannot start a scratch database: %w", err)
	}

	deadline := time.Now().Add(e.cfg.ScratchTimeout)
	for {
		err = e.docker.Exec(ctx, id, sc.ready, sc.client, io.Discard)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return 0, fmt.Errorf("the scratch database did not start in time: %w", err)
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(time.Second):
		}
	}

	if sc.roles != nil {
		if err := e.loadRoles(ctx, id, sc, file); err != nil {
			return 0, err
		}
	}
	zr, err := openGzip(file)
	if err != nil {
		return 0, err
	}
	defer zr.Close()
	input, err := sc.prepare(zr)
	if err != nil {
		return 0, err
	}
	if err := e.docker.ExecInput(ctx, id, sc.load, sc.client, input); err != nil {
		if s.Server != "" {
			return 0, fmt.Errorf("the dump does not load into %s (it must be the same version as the server's dump tool, or newer): %w", source.Image, err)
		}
		return 0, fmt.Errorf("the dump does not load: %w", err)
	}
	var out strings.Builder
	if err := e.docker.Exec(ctx, id, sc.count, sc.client, &out); err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out.String()))
}

type gzipFile struct {
	*gzip.Reader
	file *os.File
}

func (g gzipFile) Close() error { return g.file.Close() }

func openGzip(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("%s cannot be decompressed: %w", filepath.Base(path), err)
	}
	return gzipFile{zr, f}, nil
}

// loadRoles reads the dump once to create the roles it refers to.
func (e *Engine) loadRoles(ctx context.Context, id string, sc scratch, file string) error {
	zr, err := openGzip(file)
	if err != nil {
		return err
	}
	defer zr.Close()
	roles, err := postgresRoles(zr)
	if err != nil {
		return fmt.Errorf("%s cannot be read: %w", filepath.Base(file), err)
	}
	if len(roles) == 0 {
		return nil
	}
	if err := e.docker.ExecInput(ctx, id, sc.roles, sc.client, strings.NewReader(createRoles(roles))); err != nil {
		return fmt.Errorf("cannot create the roles of the database: %w", err)
	}
	return nil
}
