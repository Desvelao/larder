package runner

import (
	"slices"
	"strings"
	"testing"
)

func TestPostgresRoles(t *testing.T) {
	dump := strings.Join([]string{
		`ALTER TABLE public.assets OWNER TO app;`,
		`ALTER SCHEMA s OWNER TO "My ""Role""";`,
		`GRANT SELECT ON TABLE public.assets TO reader;`,
		`GRANT ALL ON SCHEMA s TO PUBLIC;`,
		`GRANT USAGE ON SCHEMA s TO helper WITH GRANT OPTION;`,
		`REVOKE ALL ON SCHEMA public FROM former;`,
		`ALTER DEFAULT PRIVILEGES FOR ROLE maker IN SCHEMA s GRANT SELECT ON TABLES TO viewer;`,
		`CREATE POLICY p ON public.assets FOR SELECT TO one, two USING (true);`,
		`INSERT INTO t VALUES ('` + strings.Repeat("x", 200<<10) + `');`,
		`COPY public.t (v) FROM stdin;`,
		`GRANT ALL TO fromdata;`,
		`\.`,
		`ALTER TABLE public.t OWNER TO app;`,
	}, "\n")
	got, err := postgresRoles(strings.NewReader(dump))
	want := []string{`"My ""Role"""`, "app", "helper", "maker", "one", "reader", "former", "two", "viewer"}
	slices.Sort(want)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%q %v", got, err)
	}
}
