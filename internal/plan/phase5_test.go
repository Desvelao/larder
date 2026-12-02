package plan

import (
	"strings"
	"testing"
)

func steps(items ...string) string { return header + "steps:\n" + strings.Join(items, "") }

func item(name, body string) string {
	return "  - name: " + name + "\n    " + strings.ReplaceAll(body, "; ", "\n    ") + "\n"
}

func TestPhase5ValidPlan(t *testing.T) {
	res := check(newEnv(t), steps(
		item("on", "type: maintenance_on; container: app; app: nextcloud"),
		item("stop", "type: container_stop; container: maria"),
		item("start", "type: container_start; container: maria"),
		item("db", "type: mysql_dump; container: maria; database: x; dest: DB; retention: {keep_last: 3, keep_monthly: 2, keep_yearly: 1}"),
		item("db2", "type: mysql_dump; container: maria; database: y; dest: DB; retention: {keep_last: 3}"),
		item("off", "type: maintenance_off; container: app; app: nextcloud"),
		item("snap", "type: copy; source: $ROOT/documents; dest: Snap; snapshot: true"),
		item("check", "type: verify; sample_files: 3"),
	))
	if !res.Valid {
		t.Fatal(res.Errors)
	}
	p := res.Plan
	if r := p.Steps[3].Retention; r == nil || r.KeepLast != 3 || r.KeepMonthly != 2 || r.KeepYearly != 1 {
		t.Fatalf("%+v", r)
	}
	if !p.Steps[6].Snapshot || p.Steps[0].App != "nextcloud" || len(res.Warnings) != 2 {
		t.Fatalf("%+v %v", p.Steps, res.Warnings)
	}
}

func TestPhase5Rejections(t *testing.T) {
	env := newEnv(t)
	stop := item("stop", "type: container_stop; container: maria")
	start := item("start", "type: container_start; container: maria")
	on := item("on", "type: maintenance_on; container: app; app: nextcloud")
	off := item("off", "type: maintenance_off; container: app; app: nextcloud")
	db := func(extra string) string {
		return item("db", "type: mysql_dump; container: maria; database: x; dest: DB"+extra)
	}
	pruned := db("; retention: {keep_last: 2}")
	copyTo := func(dest, extra string) string {
		return item("copy", "type: copy; source: $ROOT/documents; dest: "+dest+extra)
	}
	cases := []struct{ doc, want string }{
		{steps(stop), "needs a later container_start"},
		{steps(start), "no earlier container_stop"},
		{steps(start, stop), "no earlier container_stop"},
		{steps(stop, item("again", "type: container_stop; container: maria"), start), "already stopped"},
		{steps(stop, db(""), start), "stopped at that point"},
		{steps(on), "needs a later maintenance_off"},
		{steps(off), "no earlier maintenance_on"},
		{steps(on, item("on2", "type: maintenance_on; container: app; app: nextcloud"), off), "already in maintenance"},
		{steps(on, item("s", "type: container_stop; container: app"), off), "while it is in maintenance"},
		{steps(item("s", "type: container_stop; container: app"), on, off, item("t", "type: container_start; container: app")), "needs \"app\" running"},
		{steps(item("on", "type: maintenance_on; container: app; app: wordpress"), off), "unknown app"},
		{steps(item("on", "type: maintenance_on; container: app")), "required key \"app\""},
		{steps(item("s", "type: container_stop; container: runner"), item("t", "type: container_start; container: runner")), "protected"},
		{steps(item("s", "type: container_stop; container: ghost")), "does not exist"},
		{steps(item("s", "type: container_stop; container: maria; command: x")), "shell commands"},
		{steps(db("; retention: {}")), "retention needs"},
		{steps(db("; retention: 3")), "must be a mapping"},
		{steps(db("; retention: {keep_last: 0}")), "between 1 and 1000"},
		{steps(db("; retention: {keep_daily: 1}")), "unknown key"},
		{steps(db("; keep_last: 2; retention: {keep_last: 2}")), "not both"},
		{steps(copyTo("Docs", "; retention: {keep_last: 2}")), "unknown key"},
		{steps(pruned, copyTo("DB", "")), "prunes dumps"},
		{steps(pruned, copyTo("db/sub", "")), "prunes dumps"},
		{steps(copyTo("DB", ""), db("; retention: {keep_last: 2}")), "prunes dumps"},
		{steps(pruned, item("other", "type: mysql_dump; container: maria; database: X; dest: db")), "also writes"},
		{steps(db("; snapshot: true")), "unknown key"},
		{steps(copyTo("S", "; snapshot: yes please")), "true or false"},
		{steps(copyTo("S", "; snapshot: true"), item("o", "type: copy; source: $ROOT/other; dest: S")), "keeps snapshots"},
		{steps(copyTo("S", "; snapshot: true"), item("o", "type: copy; source: $ROOT/other; dest: S/in")), "keeps snapshots"},
		{steps(item("o", "type: copy; source: $ROOT/other; dest: S"), copyTo("S/in", "; snapshot: true")), "keeps snapshots"},
	}
	for _, c := range cases {
		res := check(env, c.doc)
		found := false
		for _, e := range res.Errors {
			found = found || strings.Contains(e.Message, c.want)
		}
		if res.Valid || !found {
			t.Errorf("%s\nwant %q, got %v", c.doc, c.want, res.Errors)
		}
	}
	// Sharing a folder is fine when the file names differ.
	if res := check(env, steps(pruned, item("o", "type: mysql_dump; container: maria; database: y; dest: DB"))); !res.Valid {
		t.Error(res.Errors)
	}
}
