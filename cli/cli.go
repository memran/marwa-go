// Package cli generates projects, modules and migrations.
package cli

import (
	"bytes"
	"embed"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"text/template"

	"github.com/memran/marwa-go/security"
)

//go:embed all:templates
var templates embed.FS

const framework = "github.com/memran/marwa-go"

const help = `marwa creates applications on the Marwa Go framework.

  marwa new NAME [-saas] [-module PATH] [-framework DIR]
      create a project in the directory NAME; -saas adds the SaaS Starter Kit
      and its web interface
  marwa make:module NAME
      add a module with a table, an API, a test and, if there is a web interface,
      a page, for example: projects
  marwa make:web
      add the web interface to a project that has the SaaS Starter Kit
  marwa make:deploy
      add Docker Compose, an installer and backups, to run the project on a
      server of your own
  marwa make:page MODULE
      add a page for a module that has none
  marwa make:migration MODULE NAME
      add an empty migration to a module
  marwa key
      print a new value for SECRETS_KEY
  marwa version`

// Run runs a command.
func Run(args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"help"}
	}
	name, args := args[0], args[1:]
	switch name {
	case "new":
		return newProject(args, out)
	case "make:module":
		if len(args) != 1 {
			return errors.New("usage: marwa make:module NAME")
		}
		return makeModule(".", args[0], out)
	case "make:web":
		if len(args) != 0 {
			return errors.New("usage: marwa make:web")
		}
		if err := makeWeb(".", "", out); err != nil {
			return err
		}
		return ignoreNodeModules(".")
	case "make:deploy":
		if len(args) != 0 {
			return errors.New("usage: marwa make:deploy")
		}
		return makeDeploy(".", "", out)
	case "make:page":
		if len(args) != 1 {
			return errors.New("usage: marwa make:page MODULE")
		}
		return makePage(".", args[0], out)
	case "make:migration":
		if len(args) != 2 {
			return errors.New("usage: marwa make:migration MODULE NAME")
		}
		return makeMigration(".", args[0], args[1], out)
	case "key":
		fmt.Fprintln(out, security.NewKey())
		return nil
	case "version":
		fmt.Fprintln(out, version())
		return nil
	case "help", "-h", "--help":
		fmt.Fprintln(out, help)
		return nil
	}
	return fmt.Errorf("there is no command %q; try marwa help", name)
}

func version() string {
	if b, ok := debug.ReadBuildInfo(); ok {
		if b.Main.Path == framework && b.Main.Version != "" {
			return b.Main.Version
		}
	}
	return "(devel)"
}

// source returns the directory of the framework if this program was built
// from one that still exists. Projects refer to it while the framework is not
// published.
func source() string {
	_, file, _, _ := runtime.Caller(0)
	dir := filepath.Dir(filepath.Dir(filepath.FromSlash(file)))
	if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err != nil || !strings.HasPrefix(string(b), "module "+framework) || strings.Contains(file, "/pkg/mod/") {
		return ""
	}
	return dir
}

var projectName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

func newProject(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("new", flag.ContinueOnError)
	flags.SetOutput(out)
	saas := flags.Bool("saas", false, "add the SaaS Starter Kit")
	modulePath := flags.String("module", "", "path of the Go module; default NAME")
	dir := flags.String("framework", source(), "directory of the framework, if it is not to be downloaded")
	var name string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") { // the name may come first
		name, args = args[0], args[1:]
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if name == "" {
		name = flags.Arg(0)
	}
	if !projectName.MatchString(filepath.Base(name)) {
		return errors.New("usage: marwa new NAME [-saas]; the name has lower case letters, digits and hyphens")
	}
	target := name
	name = filepath.Base(name)
	if *modulePath == "" {
		*modulePath = name
	}
	if list, err := os.ReadDir(target); err == nil && len(list) > 0 {
		return fmt.Errorf("the directory %s is not empty", target)
	}
	data := map[string]any{"Name": name, "Module": *modulePath, "SaaS": *saas, "Framework": framework, "Go": strings.TrimPrefix(strings.Fields(runtime.Version())[0], "go")}
	if err := render("templates/project", target, data); err != nil {
		return err
	}
	if err := makeDeploy(target, name, io.Discard); err != nil {
		return err
	}
	if *saas {
		if err := makeWeb(target, name, io.Discard); err != nil {
			return err
		}
	}
	if err := makeModule(target, "notes", io.Discard); err != nil {
		return err
	}
	steps := [][]string{{"mod", "init", *modulePath}}
	if *dir != "" {
		abs, err := filepath.Abs(*dir)
		if err != nil {
			return err
		}
		steps = append(steps, []string{"mod", "edit", "-require=" + framework + "@v0.0.0", "-replace=" + framework + "=" + filepath.ToSlash(abs)})
	}
	for _, s := range append(steps, []string{"mod", "tidy"}) {
		c := exec.Command("go", s...)
		c.Dir = target
		if b, err := c.CombinedOutput(); err != nil {
			return fmt.Errorf("the files are in %s, but go %s failed: %w\n%s", target, strings.Join(s, " "), err, b)
		}
	}
	if *saas {
		if err := ignoreNodeModules(target); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "Created %s. Next:\n\n  cd %s\n", name, target)
	if *saas {
		fmt.Fprintln(out, buildWeb+"\n  docker compose -f compose.dev.yml up -d")
	}
	fmt.Fprintln(out, "  go run .")
	return nil
}

// render writes the files under a directory. Names ending in .tmpl are
// templates with << >>, and in .tpl with [[ ]], for files that need <<. "dot-" stands for "." at the
// start of names, and TABLE for the name of the table. Templates that come out empty are left out.
func render(from, to string, data map[string]any) error {
	return fs.WalkDir(templates, from, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(templates, p)
		if err != nil {
			return err
		}
		content := bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		if ext := path.Ext(p); ext == ".tmpl" || ext == ".tpl" {
			left, right := "<<", ">>"
			if ext == ".tpl" {
				left, right = "[[", "]]"
			}
			t, err := template.New(p).Delims(left, right).Parse(string(content))
			if err != nil {
				return err
			}
			var body bytes.Buffer
			if err := t.Execute(&body, data); err != nil {
				return err
			}
			content = body.Bytes()
		}
		if len(bytes.TrimSpace(content)) == 0 {
			return nil
		}
		dir, base := path.Split(strings.Replace(strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(p, from+"/"), ".tmpl"), ".tpl"), "TABLE", fmt.Sprint(data["Table"]), 1))
		if strings.HasSuffix(base, ".go") {
			if content, err = format.Source(content); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
		}
		target := filepath.Join(to, filepath.FromSlash(dir), strings.Replace(base, "dot-", ".", 1))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(base, ".sh") {
			mode = 0o755
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode) // never overwrites
		if err != nil {
			return err
		}
		_, err = f.Write(content)
		return errors.Join(err, f.Close())
	})
}

var moduleName = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

const (
	modulesFile  = "modules.go"
	importMarker = "// marwa:imports"
	moduleMarker = "// marwa:modules"
)

func makeModule(dir, name string, out io.Writer) error {
	pkg := strings.ReplaceAll(name, "_", "")
	if !moduleName.MatchString(name) || token.IsKeyword(pkg) {
		return errors.New("the name of a module has lower case letters, digits and underscores, such as projects or price_lists")
	}
	for _, taken := range []string{"app", "saas", "main", "modules", "audit", "mail", "accounts", "billing", "webhooks", "web", "webui"} {
		if pkg == taken {
			return fmt.Errorf("the name %s is taken", name)
		}
	}
	file := filepath.Join(dir, modulesFile)
	b, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("run this in the directory of a project: %w", err)
	}
	list := string(b)
	if !strings.Contains(list, importMarker) || !strings.Contains(list, moduleMarker) {
		return fmt.Errorf("%s has lost its comments %q and %q", modulesFile, importMarker, moduleMarker)
	}
	target := filepath.Join(dir, "internal", pkg)
	if _, err := os.Stat(target); err == nil {
		return fmt.Errorf("%s exists already", target)
	}
	hasWeb := exists(filepath.Join(dir, menuFile))
	if hasWeb && exists(pageOf(dir, name)) {
		return fmt.Errorf("there is a page %s already", pageOf(dir, name))
	}
	prefix, err := modulePathOf(dir, list)
	if err != nil {
		return err
	}
	data := names(name)
	data["SaaS"] = strings.Contains(list, "saas.Modules(")
	if err := render("templates/module", target, data); err != nil {
		return err
	}
	list = strings.Replace(list, importMarker, "\""+prefix+"/internal/"+pkg+"\"\n"+importMarker, 1)
	list = strings.Replace(list, moduleMarker, pkg+".New(),\n"+moduleMarker, 1)
	formatted, err := format.Source([]byte(list))
	if err != nil {
		return err
	}
	if err := os.WriteFile(file, formatted, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "Created %s and added it to %s.\n", filepath.ToSlash(target), modulesFile)
	if hasWeb {
		return makePage(dir, name, out)
	}
	return nil
}

func exists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}

// names returns what templates call a module and its things.
func names(name string) map[string]any {
	one, many := singular(name), strings.ReplaceAll(name, "_", " ")
	return map[string]any{"Package": strings.ReplaceAll(name, "_", ""), "Table": name, "Type": camel(one), "One": strings.ReplaceAll(one, "_", " "), "Many": many,
		"Title": strings.ToUpper(many[:1]) + many[1:], "Path": strings.ReplaceAll(name, "_", "-"), "Framework": framework}
}

const (
	menuFile   = "web/src/lib/menu.ts"
	menuMarker = "// marwa:menu"
	buildWeb   = "  npm --prefix web ci\n  npm --prefix web run build"
)

func pageOf(dir, module string) string {
	return filepath.Join(dir, "web/src/routes", strings.ReplaceAll(module, "_", "-"))
}

// makePage adds a page for a module, and an item of the menu.
func makePage(dir, name string, out io.Writer) error {
	if !moduleName.MatchString(name) || !exists(filepath.Join(dir, "internal", strings.ReplaceAll(name, "_", ""))) {
		return fmt.Errorf("there is no module %q", name)
	}
	file := filepath.Join(dir, menuFile)
	b, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("the project has no web interface; try marwa make:web: %w", err)
	}
	before, after, ok := strings.Cut(string(b), menuMarker)
	if !ok {
		return fmt.Errorf("%s has lost its comment %q", menuFile, menuMarker)
	}
	data, target := names(name), pageOf(dir, name)
	if exists(target) {
		return fmt.Errorf("there is a page %s already", target)
	}
	if err := render("templates/page", target, data); err != nil {
		return err
	}
	// The item before gets a comma, unless it has one.
	head := strings.TrimRight(before, " \t\r\n")
	indent := before[len(head):]
	if !strings.HasSuffix(head, ",") && !strings.HasSuffix(head, "[") {
		head += ","
	}
	item := fmt.Sprintf("{ to: '/%s', text: '%s', icon: 'list', needs: '%s.read' },", data["Path"], data["Title"], name)
	if err := os.WriteFile(file, []byte(head+indent+item+indent+menuMarker+after), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "Created %s and added it to the menu. To see it, build the web interface again:\n%s\n", filepath.ToSlash(target), "  npm --prefix web run build")
	return nil
}

// makeWeb adds the web interface. name is that of the project; if it is empty,
// it comes from the path of the module.
func makeWeb(dir, name string, out io.Writer) error {
	file, target := filepath.Join(dir, modulesFile), filepath.Join(dir, "web")
	b, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("run this in the directory of a project: %w", err)
	}
	list := string(b)
	if !strings.Contains(list, "saas.Modules(") {
		return errors.New("the web interface belongs to the SaaS Starter Kit, which this project does not have")
	}
	if !strings.Contains(list, importMarker) || !strings.Contains(list, moduleMarker) {
		return fmt.Errorf("%s has lost its comments %q and %q", modulesFile, importMarker, moduleMarker)
	}
	if exists(target) {
		return fmt.Errorf("%s exists already", target)
	}
	prefix, err := modulePathOf(dir, list)
	if err != nil {
		return err
	}
	if name == "" {
		name = path.Base(prefix)
	}
	title := strings.ReplaceAll(name, "-", " ")
	if err := render("templates/web", target, map[string]any{"Name": name, "Title": strings.ToUpper(title[:1]) + title[1:]}); err != nil {
		return err
	}
	list = strings.Replace(list, importMarker, "\""+framework+"/webui\"\n\""+prefix+"/web\"\n"+importMarker, 1)
	list = strings.Replace(list, moduleMarker, "webui.New(web.Files()),\n"+moduleMarker, 1)
	formatted, err := format.Source([]byte(list))
	if err != nil {
		return err
	}
	if err := os.WriteFile(file, formatted, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "Created %s and added it to %s. Build it, then start the application again:\n%s\n", filepath.ToSlash(target), modulesFile, buildWeb)
	return nil
}

// makeDeploy adds what a server needs, and the credentials for it.
func makeDeploy(dir, name string, out io.Writer) error {
	b, err := os.ReadFile(filepath.Join(dir, modulesFile))
	if err != nil {
		return fmt.Errorf("run this in the directory of a project: %w", err)
	}
	if name == "" {
		prefix, err := modulePathOf(dir, string(b))
		if err != nil {
			return err
		}
		name = strings.ToLower(path.Base(prefix))
	}
	if !projectName.MatchString(name) {
		return fmt.Errorf("Docker needs a simpler name than %q", name)
	}
	for _, f := range []string{"docker-compose.yml", "compose.yml", "Dockerfile", "install.sh", "deploy/config"} {
		if exists(filepath.Join(dir, f)) {
			return fmt.Errorf("there is a file %s already; rename or remove it first", f)
		}
	}
	saas := strings.Contains(string(b), "saas.Modules(")
	if err := render("templates/deploy", dir, map[string]any{"Name": name, "SaaS": saas}); err != nil {
		return err
	}
	if err := addCredentials(filepath.Join(dir, ".env"), saas); err != nil {
		return err
	}
	fmt.Fprintln(out, "Created docker-compose.yml, Dockerfile, install.sh and deploy, and added credentials to .env. See deploy/README.md.")
	return nil
}

// addCredentials does the same as deploy/gen-env.sh, which needs a shell.
func addCredentials(file string, saas bool) error {
	b, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	text := strings.TrimRight(string(b), "\r\n")
	set := func(name, value string) {
		if !regexp.MustCompile(`(?m)^` + name + `=.`).MatchString(text) {
			text += "\n" + name + "=" + value
		}
	}
	set("SECRETS_KEY", security.NewKey())
	if saas {
		text += "\n"
		set("ADMIN_EMAIL", "admin@example.com")
		set("ADMIN_PASSWORD", security.NewKey()[:24])
	}
	text += "\n# Only for docker-compose.yml:"
	for _, name := range []string{"POSTGRES_PASSWORD", "APP_DB_PASSWORD", "VALKEY_PASSWORD", "CLICKHOUSE_PASSWORD"} {
		set(name, security.NewKey()[:48])
	}
	set("NATS_TOKEN", "t"+security.NewKey()[:48])
	return os.WriteFile(file, []byte(strings.TrimLeft(text, "\n")+"\n"), 0o600)
}

// ignoreNodeModules keeps ./... out of packages of npm, some of which have Go code.
func ignoreNodeModules(dir string) error {
	c := exec.Command("go", "mod", "edit", "-ignore=./web/node_modules")
	c.Dir = dir
	if b, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("go mod edit: %w\n%s", err, b)
	}
	return nil
}

var moduleLine = regexp.MustCompile(`(?m)^(?:module|// Module:)\s+(\S+)`)

// modulePathOf reads the path of the project from go.mod, or, before there is
// one, from the comment in modules.go.
func modulePathOf(dir, list string) (string, error) {
	if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		list = string(b)
	}
	m := moduleLine.FindStringSubmatch(list)
	if m == nil {
		return "", errors.New("go.mod does not name the module")
	}
	return strings.Trim(m[1], `"`), nil
}

func singular(s string) string {
	switch {
	case strings.HasSuffix(s, "ies") && len(s) > 4:
		return s[:len(s)-3] + "y"
	case strings.HasSuffix(s, "sses") || strings.HasSuffix(s, "xes") || strings.HasSuffix(s, "ches") || strings.HasSuffix(s, "shes"):
		return s[:len(s)-2]
	case strings.HasSuffix(s, "s") && !strings.HasSuffix(s, "ss") && !strings.HasSuffix(s, "us") && !strings.HasSuffix(s, "is"):
		return s[:len(s)-1]
	}
	return s
}

func camel(s string) string {
	var b strings.Builder
	for p := range strings.SplitSeq(s, "_") {
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	return b.String()
}

func makeMigration(dir, module, name string, out io.Writer) error {
	if !moduleName.MatchString(name) {
		return errors.New("the name of a migration has lower case letters, digits and underscores, such as add_price")
	}
	files := filepath.Join(dir, "internal", strings.ReplaceAll(module, "_", ""), "migrations")
	list, err := os.ReadDir(files)
	if err != nil {
		return fmt.Errorf("the module %s has no migrations: %w", module, err)
	}
	last := 0
	for _, f := range list {
		n := 0
		_, _ = fmt.Sscanf(f.Name(), "%d_", &n)
		last = max(last, n)
	}
	target := filepath.Join(files, fmt.Sprintf("%04d_%s.sql", last+1, name))
	if err := os.WriteFile(target, []byte("-- Do not change this file once it was applied; add another one instead.\n"), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "Created %s.\n", filepath.ToSlash(target))
	return nil
}
