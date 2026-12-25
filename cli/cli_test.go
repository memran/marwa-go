package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memran/marwa-go/testkit"
)

// The projects that the command makes have to compile and pass their tests.
func TestProjects(t *testing.T) {
	testkit.Service(t, "TEST_DATABASE_URL")
	for name, args := range map[string][]string{"plain": nil, "saas": {"-saas", "-module", "example.com/shop"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "my-shop")
			if err := Run(append([]string{"new", dir}, args...), io.Discard); err != nil {
				t.Fatal(err)
			}
			if err := makeModule(dir, "price_lists", io.Discard); err != nil {
				t.Fatal(err)
			}
			if err := makeMigration(dir, "price_lists", "add_note", io.Discard); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "internal/pricelists/migrations/0002_add_note.sql")); err != nil {
				t.Error(err)
			}
			menu, _ := os.ReadFile(filepath.Join(dir, menuFile))
			if page := exists(filepath.Join(pageOf(dir, "price_lists"), "+page.svelte")); page != (name == "saas") || page != strings.Contains(string(menu), "to: '/price-lists', text: 'Price lists', icon: 'list', needs: 'price_lists.read'") {
				t.Errorf("the page of the module: %v\n%s", page, menu)
			}
			if err := makeWeb(dir, "", io.Discard); err == nil {
				t.Error("the web interface was overwritten, or added without the kit")
			}
			checkDeploy(t, dir, name == "saas")
			for _, args := range [][]string{{"vet", "./..."}, {"test", "./..."}, {"run", ".", "help"}} {
				c := exec.Command("go", args...)
				c.Dir = dir
				c.Env = append(os.Environ(), "TEST_ALL=1")
				out, err := c.CombinedOutput()
				if err != nil {
					t.Fatalf("go %v: %v\n%s", args, err, out)
				}
				if args[0] == "test" && strings.Count(string(out), "ok ") != 2 {
					t.Errorf("not all tests ran:\n%s", out)
				}
			}
			if out, _ := exec.Command("gofmt", "-l", dir).CombinedOutput(); len(out) > 0 {
				t.Errorf("not formatted: %s", out)
			}
			if err := Run([]string{"new", dir}, io.Discard); err == nil {
				t.Error("a project was overwritten")
			}
		})
	}
}

// checkDeploy looks at what is necessary to run the project on a server.
func checkDeploy(t *testing.T, dir string, saas bool) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Error(err)
		}
		return string(b)
	}
	compose, env := read("docker-compose.yml"), read(".env")
	if !strings.Contains(compose, "\nname: my-shop-server\n") || !strings.Contains(compose, "<<: *defaults") || strings.Contains(compose, "[[") {
		t.Error("the template of docker-compose.yml was not filled in")
	}
	if strings.Contains(compose, "MAIL_LOG") != saas || strings.Contains(env, "ADMIN_PASSWORD=") != saas {
		t.Error("settings of the kit, without the kit or missing")
	}
	for _, f := range []string{"install.sh", "deploy/gen-env.sh", "deploy/restore.sh", "deploy/backup/run.sh", "deploy/config/init-db.sh"} {
		if s := read(f); !strings.HasPrefix(s, "#!/bin/") || strings.Contains(s, "\r") || strings.Contains(s, "[[") && !strings.Contains(s, "bash") {
			t.Errorf("%s would not run on a server", f)
		}
	}
	if err := makeDeploy(dir, "", io.Discard); err == nil {
		t.Error("the files for a server were overwritten")
	}

	// A project from before: its own settings stay as they are.
	for _, f := range []string{"docker-compose.yml", "Dockerfile", "install.sh", "deploy"} {
		if err := os.RemoveAll(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
	if err := makeDeploy(dir, "", io.Discard); err != nil {
		t.Error(err)
	}
	after := read(".env")
	for line := range strings.Lines(env) {
		if name, _, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") && (!strings.Contains(after, line) || strings.Count("\n"+after, "\n"+name+"=") != 1) {
			t.Errorf("%s was changed or doubled", name)
		}
	}
}

func TestNames(t *testing.T) {
	for in, want := range map[string]string{"notes": "note", "categories": "category", "boxes": "box", "status": "status", "price_lists": "price_list", "news": "new"} {
		if got := singular(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
	for _, name := range []string{"", "Notes", "a-b", "func", "accounts", "../x"} {
		if makeModule(t.TempDir(), name, io.Discard) == nil {
			t.Error("accepted the module name", name)
		}
	}
	if Run([]string{"new", "Bad Name"}, io.Discard) == nil {
		t.Error("accepted a bad project name")
	}
}
