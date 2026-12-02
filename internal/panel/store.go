package panel

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	_ "modernc.org/sqlite"

	"server-backup/internal/runnerapi"
)

const schema = `
CREATE TABLE IF NOT EXISTS users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  password TEXT NOT NULL,
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  token TEXT NOT NULL UNIQUE,
  kind TEXT NOT NULL,
  name TEXT NOT NULL,
  ip TEXT NOT NULL,
  lifetime INTEGER NOT NULL,
  created INTEGER NOT NULL,
  last_seen INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS runs (id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS jobs (id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS plan_saves (plan TEXT PRIMARY KEY, user TEXT NOT NULL, at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS audit (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  at INTEGER NOT NULL,
  user TEXT NOT NULL,
  device TEXT NOT NULL,
  ip TEXT NOT NULL,
  action TEXT NOT NULL,
  target TEXT NOT NULL,
  detail TEXT NOT NULL,
  outcome TEXT NOT NULL
);
`

// migrate adds what a database made by an earlier version lacks.
func migrate(db *sql.DB) error {
	// Phone pairing was removed: drop its codes and the sessions of paired apps.
	if _, err := db.Exec("DROP TABLE IF EXISTS pair_codes"); err != nil {
		return err
	}
	if _, err := db.Exec("DELETE FROM sessions WHERE kind != 'browser'"); err != nil {
		return err
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('users') WHERE name = 'role'").Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		// Everyone could do everything before roles, so existing users are admins.
		_, err := db.Exec("ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'admin'")
		return err
	}
	return nil
}

// Store is the panel's SQLite state.
type Store struct{ db *sql.DB }

// OpenStore opens or creates the database at path.
func OpenStore(path string) (*Store, error) {
	dsn := (&url.URL{Scheme: "file", Path: path,
		RawQuery: "_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection keeps writes serialised; the load is tiny.
	db.SetMaxOpenConns(1)
	_, err = db.Exec(schema)
	if err == nil {
		err = migrate(db)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// User is a panel account.
type User struct {
	ID      int64     `json:"id"`
	Name    string    `json:"username"`
	Role    string    `json:"role"`
	Created time.Time `json:"created"`
	hash    string
}

// Session is a signed-in browser.
type Session struct {
	ID       int64     `json:"id"`
	UserID   int64     `json:"-"`
	User     string    `json:"username"`
	Role     string    `json:"-"`
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	IP       string    `json:"ip"`
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"lastSeen"`
	Current  bool      `json:"current"`
	// extended is the lifetime when this use has just moved the expiry.
	extended time.Duration
}

var errNotFound = errors.New("not found")

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Store) UserCount() (n int, err error) {
	err = s.db.QueryRow("SELECT count(*) FROM users").Scan(&n)
	return
}

// CreateFirstUser creates the admin account only if there is none yet.
func (s *Store) CreateFirstUser(name, hash string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO users(name, password, created)
		SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM users)`, name, hash, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, errNotFound
	}
	return res.LastInsertId()
}

func (s *Store) CreateUser(name, hash, role string) error {
	_, err := s.db.Exec("INSERT INTO users(name, password, role, created) VALUES (?, ?, ?, ?)", name, hash, role, time.Now().Unix())
	return err
}

// errLastAdmin protects the only account that can administer the panel.
var errLastAdmin = errors.New("the panel needs at least one administrator")

// otherAdmins is a condition that holds while another administrator remains.
const otherAdmins = "EXISTS (SELECT 1 FROM users o WHERE o.role = 'admin' AND o.id != users.id)"

// SetRole changes what a user may do.
func (s *Store) SetRole(id int64, role string) error {
	if _, err := s.UserByID(id); err != nil {
		return err
	}
	res, err := s.db.Exec("UPDATE users SET role = ?1 WHERE id = ?2 AND (?1 = 'admin' OR "+otherAdmins+")", role, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errLastAdmin
	}
	return nil
}

func (s *Store) userWhere(where string, arg any) (User, error) {
	var u User
	var created int64
	err := s.db.QueryRow("SELECT id, name, password, role, created FROM users WHERE "+where, arg).
		Scan(&u.ID, &u.Name, &u.hash, &u.Role, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return u, errNotFound
	}
	u.Created = time.Unix(created, 0)
	return u, err
}

func (s *Store) UserByName(name string) (User, error) { return s.userWhere("name = ?", name) }
func (s *Store) UserByID(id int64) (User, error)      { return s.userWhere("id = ?", id) }

func (s *Store) Users() ([]User, error) {
	rows, err := s.db.Query("SELECT id, name, role, created FROM users ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		var created int64
		if err := rows.Scan(&u.ID, &u.Name, &u.Role, &created); err != nil {
			return nil, err
		}
		u.Created = time.Unix(created, 0)
		out = append(out, u)
	}
	return out, rows.Err()
}

// DeleteUser removes a user, and with it their sessions.
func (s *Store) DeleteUser(id int64) error {
	return s.deleteOne("DELETE FROM users WHERE id = ? AND (role != 'admin' OR "+otherAdmins+")", id)
}

// SetPassword changes a password and signs the user out everywhere else.
func (s *Store) SetPassword(userID int64, hash string, keepSession int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE users SET password = ? WHERE id = ?", hash, userID); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM sessions WHERE user_id = ? AND id != ?", userID, keepSession); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CreateSession(userID int64, token, kind, name, ip string, lifetime time.Duration) error {
	now := time.Now().Unix()
	_, err := s.db.Exec(`INSERT INTO sessions(user_id, token, kind, name, ip, lifetime, created, last_seen)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, userID, hashToken(token), kind, name, ip, int64(lifetime.Seconds()), now, now)
	return err
}

// Authenticate returns the live session for token and notes that it was seen.
// A session expires when unused for its lifetime.
func (s *Store) Authenticate(token, ip string, now time.Time) (Session, error) {
	var x Session
	var created, seen, lifetime int64
	err := s.db.QueryRow(`SELECT s.id, s.user_id, u.name, u.role, s.kind, s.name, s.ip, s.created, s.last_seen, s.lifetime
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token = ? AND s.last_seen + s.lifetime > ?`, hashToken(token), now.Unix()).
		Scan(&x.ID, &x.UserID, &x.User, &x.Role, &x.Kind, &x.Name, &x.IP, &created, &seen, &lifetime)
	if errors.Is(err, sql.ErrNoRows) {
		return x, errNotFound
	}
	if err != nil {
		return x, err
	}
	x.Created, x.LastSeen = time.Unix(created, 0), time.Unix(seen, 0)
	if now.Unix()-seen >= 30 || ip != x.IP {
		x.LastSeen, x.IP = now, ip
		x.extended = time.Duration(lifetime) * time.Second
		_, err = s.db.Exec("UPDATE sessions SET last_seen = ?, ip = ? WHERE id = ?", now.Unix(), ip, x.ID)
	}
	return x, err
}

func (s *Store) Sessions(now time.Time) ([]Session, error) {
	if _, err := s.db.Exec("DELETE FROM sessions WHERE last_seen + lifetime <= ?", now.Unix()); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT s.id, s.user_id, u.name, s.kind, s.name, s.ip, s.created, s.last_seen
		FROM sessions s JOIN users u ON u.id = s.user_id ORDER BY s.last_seen DESC, s.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		var x Session
		var created, seen int64
		if err := rows.Scan(&x.ID, &x.UserID, &x.User, &x.Kind, &x.Name, &x.IP, &created, &seen); err != nil {
			return nil, err
		}
		x.Created, x.LastSeen = time.Unix(created, 0), time.Unix(seen, 0)
		out = append(out, x)
	}
	return out, rows.Err()
}

// Session returns one session.
func (s *Store) Session(id int64) (Session, error) {
	var x Session
	err := s.db.QueryRow(`SELECT s.id, s.user_id, u.name, s.name FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = ?`, id).Scan(&x.ID, &x.UserID, &x.User, &x.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return x, errNotFound
	}
	return x, err
}

// DeleteSession revokes a session; its token stops working at once.
func (s *Store) DeleteSession(id int64) error {
	return s.deleteOne("DELETE FROM sessions WHERE id = ?", id)
}

func (s *Store) deleteOne(query string, id int64) error {
	res, err := s.db.Exec(query, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (s *Store) Setting(key string) (value string, err error) {
	err = s.db.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec("INSERT INTO settings(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	return err
}

// SaveRuns records the runner's history in the panel database.
func (s *Store) SaveRuns(runs []runnerapi.Run) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range runs {
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO runs(id, data) VALUES (?, ?)
			ON CONFLICT(id) DO UPDATE SET data = excluded.data WHERE data != excluded.data`, r.ID, string(data)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Runs returns the history, newest first.
func (s *Store) Runs(limit int) ([]runnerapi.Run, error) { return s.RunsBefore("", limit) }

// RunsBefore returns runs newest first, only those older than the run before
// if it is not "". Run IDs start with their start time, so they sort by it.
func (s *Store) RunsBefore(before string, limit int) ([]runnerapi.Run, error) {
	rows, err := s.db.Query("SELECT data FROM runs WHERE ? = '' OR id < ? ORDER BY id DESC LIMIT ?", before, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []runnerapi.Run{}
	for rows.Next() {
		var data string
		var r runnerapi.Run
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PlanSave says who last saved a plan from the panel.
type PlanSave struct {
	User string    `json:"user"`
	At   time.Time `json:"at"`
}

func (s *Store) NotePlanSave(plan, user string) error {
	_, err := s.db.Exec(`INSERT INTO plan_saves(plan, user, at) VALUES (?, ?, ?)
		ON CONFLICT(plan) DO UPDATE SET user = excluded.user, at = excluded.at`, plan, user, time.Now().Unix())
	return err
}

func (s *Store) PlanSave(plan string) *PlanSave {
	var p PlanSave
	var at int64
	if s.db.QueryRow("SELECT user, at FROM plan_saves WHERE plan = ?", plan).Scan(&p.User, &at) != nil {
		return nil
	}
	p.At = time.Unix(at, 0)
	return &p
}
