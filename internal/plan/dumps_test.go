package plan

import (
	"strings"
	"testing"
)

func TestDumps(t *testing.T) {
	env := newEnv(t)
	ok := "dumps:\n  - {name: immich, type: postgres_dump, container: immich_postgres, database: immich, every: day, at: '03:00', retention: {keep_last: 7}}\n" +
		"  - {name: app, type: sqlite_snapshot, source: " + env.root + "/documents/app.db, every: Sunday, at: '23:59'}\n"
	res := ParseDumps([]byte(ok), env)
	if !res.Valid || len(res.Dumps) != 2 || len(res.Warnings) != 1 || res.Dumps[1].Every != "sunday" {
		t.Fatalf("%+v", res)
	}
	for _, empty := range []string{"", "dumps: []\n", "# nothing yet\n"} {
		if res := ParseDumps([]byte(empty), env); !res.Valid || len(res.Dumps) != 0 {
			t.Errorf("%q: %+v", empty, res)
		}
	}
	entry := func(body string) string { return "dumps:\n  - {" + body + "}\n" }
	base := "name: a, type: mysql_dump, container: maria, database: x, every: day, at: '01:00'"
	for doc, want := range map[string]string{
		"x: 1\n":                 "unknown key",
		"dumps: 3\n":             "must be a list",
		entry("name: a"):         `required key "type"`,
		entry(base + ", run: x"): "shell commands",
		entry(strings.Replace(base, "name: a", "name: ../a", 1)):                              "lower-case",
		entry(strings.Replace(base, "mysql_dump", "copy", 1)):                                 "unknown type",
		entry(strings.Replace(base, "maria", "ghost", 1)):                                     "does not exist",
		entry(strings.Replace(base, "database: x", "database: 'a;b'", 1)):                     "invalid database",
		entry(base + ", source: /etc/passwd"):                                                 "does not apply",
		entry(strings.Replace(base, "every: day", "every: hour", 1)):                          "weekday",
		entry(strings.Replace(base, "'01:00'", "'24:00'", 1)):                                 "time such as",
		entry(strings.Replace(base, ", at: '01:00'", "", 1)):                                  `required key "at"`,
		entry(base + ", retention: {keep_last: 0}"):                                           "between 1",
		entry("name: a, type: sqlite_snapshot, source: /etc/passwd, every: day, at: '01:00'"): "under",
		"dumps:\n  - {" + base + "}\n  - {" + base + "}\n":                                    "two dumps",
	} {
		res := ParseDumps([]byte(doc), env)
		found := false
		for _, e := range res.Errors {
			found = found || strings.Contains(e.Message, want)
		}
		if res.Valid || !found {
			t.Errorf("%q: want %q, got %v", doc, want, res.Errors)
		}
	}
}
