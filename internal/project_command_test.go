package libro

import (
	"database/sql"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestProjectDirIsOneShellArgument(t *testing.T) {
	dir := "/tmp/a'b $(printf INJECTED >&2); `printf INJECTED >&2`"
	want := `nvim '/tmp/a'"'"'b $(printf INJECTED >&2); ` + "`printf INJECTED >&2`'"
	for _, template := range []string{"nvim __dir__", `nvim "__dir__"`, "nvim '__dir__'"} {
		if got := withProjectDir(template, dir); got != want {
			t.Fatalf("withProjectDir(%q) = %s, want %s", template, got, want)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	for _, template := range []string{
		`printf '%s' __dir__`,
		`printf '%s' "__dir__"`,
		`printf '%s' '__dir__'`,
		`printf '%s' "pre/__dir__/post"`,
		`printf '%s' 'pre/__dir__/post'`,
	} {
		cmd := exec.Command("bash", "--noprofile", "--norc", "-c", withProjectDir(template, dir))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%q failed: %v (%s)", template, err, out)
		}
		expected := dir
		if template[len(template)-5:len(template)-1] == "post" {
			expected = "pre/" + dir + "/post"
		}
		if string(out) != expected {
			t.Fatalf("%q produced %q, want %q", template, string(out), expected)
		}
	}
}

func TestProjectCommandPersistence(t *testing.T) {
	original := db
	path := filepath.Join(t.TempDir(), "settings.db")
	var err error
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(); db = original })
	createTables()
	if err := setProjectCommand("/project/a", "  bun src/dev.ts  "); err != nil {
		t.Fatal(err)
	}
	if err := setProjectCommand("/project/b", "air"); err != nil {
		t.Fatal(err)
	}
	if err := setProjectCommand("/project/a", "bad\x00command"); err == nil {
		t.Fatal("accepted null character")
	}
	if err := saveApplicationSettings("/project/a", applicationSettings{Mode: "thread", Port: 4321}); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []applicationSettings{{Mode: "other"}, {Mode: "thread", Port: -1}, {Mode: "thread", Port: 65536}} {
		if err := saveApplicationSettings("/project/a", invalid); err == nil {
			t.Fatal("invalid application settings accepted")
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if got := loadApplicationSettings("/project/a"); got.Mode != "thread" || got.Port != 4321 {
		t.Fatalf("application settings did not persist: %+v", got)
	}
	if got := loadApplicationSettings("/project/b"); got.Mode != "thread" || got.Port != 0 {
		t.Fatal("unconfigured projects should default to per-thread mode")
	}
	if projectCommand("/project/a") != "bun src/dev.ts" || projectCommand("/project/b") != "air" || projectCommand("/project/unknown") != "" {
		t.Fatal("commands were not saved per folder")
	}
	if err := setProjectCommand("/project/a", ""); err != nil {
		t.Fatal(err)
	}
	if projectCommand("/project/a") != "" || projectCommand("/project/b") != "air" {
		t.Fatal("clearing command affected another project")
	}
}
