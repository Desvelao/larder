package runner

// A pg_dump names the roles that own and may use things, but does not create
// them: they belong to the whole database server. A restore test loads into a
// new server, so it has to create them first.

import (
	"bufio"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
)

const maxRoles = 1000

// roleName is a role as pg_dump writes it: bare, or in double quotes.
const roleName = `(?:"(?:[^"]|"")+"|[\p{L}_][\p{L}\p{N}_$]*)`

var rolePatterns = []*regexp.Regexp{
	regexp.MustCompile(`^ALTER .* OWNER TO (` + roleName + `);$`),
	regexp.MustCompile(`^(?:GRANT|ALTER DEFAULT PRIVILEGES) .* TO (` + roleName + `)(?: WITH GRANT OPTION)?;$`),
	regexp.MustCompile(`^(?:REVOKE|ALTER DEFAULT PRIVILEGES) .* FROM (` + roleName + `);$`),
	regexp.MustCompile(`^ALTER DEFAULT PRIVILEGES FOR ROLE (` + roleName + `) `),
	// A policy may list several roles.
	regexp.MustCompile(`^CREATE POLICY .*? TO (` + roleName + `(?:, ` + roleName + `)*)(?: USING | WITH CHECK |;$)`),
}

var eachRole = regexp.MustCompile(roleName)

// postgresRoles lists the roles a plain pg_dump refers to, as written in it.
func postgresRoles(r io.Reader) ([]string, error) {
	lines := bufio.NewReaderSize(r, 64<<10)
	found := map[string]bool{}
	data, long := false, false // inside the rows of a COPY; inside a long line
	for {
		chunk, err := lines.ReadSlice('\n')
		full := errors.Is(err, bufio.ErrBufferFull)
		if err != nil && !full && !errors.Is(err, io.EOF) {
			return nil, err
		}
		// Statements that name roles are short: longer lines are passed over.
		if !long && !full {
			line := strings.TrimRight(string(chunk), "\r\n")
			switch {
			case data:
				data = line != `\.`
			case strings.HasPrefix(line, "COPY ") && strings.HasSuffix(line, " FROM stdin;"):
				data = true
			default:
				for _, p := range rolePatterns {
					if m := p.FindStringSubmatch(line); m != nil {
						for _, role := range eachRole.FindAllString(m[1], -1) {
							if len(found) < maxRoles && !strings.EqualFold(role, "PUBLIC") {
								found[role] = true
							}
						}
					}
				}
			}
		}
		long = full
		if errors.Is(err, io.EOF) {
			break
		}
	}
	out := make([]string, 0, len(found))
	for role := range found {
		out = append(out, role)
	}
	slices.Sort(out)
	return out, nil
}

// createRoles is the script that makes them. Some exist already; psql carries
// on past those unless told to stop at the first error.
func createRoles(roles []string) string {
	var s strings.Builder
	for _, role := range roles {
		s.WriteString("CREATE ROLE " + role + ";\n")
	}
	return s.String()
}
