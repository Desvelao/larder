// Package version holds the app's name and release version, set at build time:
//
//	-ldflags "-X server-backup/internal/version.Name=Larder -X server-backup/internal/version.Version=1.2.3"
//
// Name comes from app.env. ./dev.sh, the Dockerfiles and GoReleaser set it.
package version

import "strings"

// Name is the app's name as people see it. Builds that do not set it stop at
// start-up, since Slug names folders on backup drives.
var Name string

// Slug is Name in lower case. It names files, folders, the runner socket and
// Docker labels, including the run history folder on each drive.
var Slug = strings.ToLower(Name)

// Version is "dev" in builds that do not set it.
var Version = "dev"

func init() {
	if Name == "" {
		panic("built without the app name: build with -ldflags \"-X server-backup/internal/version.Name=<APP_NAME from app.env>\" (./dev.sh does this)")
	}
}
