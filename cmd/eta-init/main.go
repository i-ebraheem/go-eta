// Command eta-init writes the seam that makes ETA support optional in an
// application: a neutral interface, the go-eta implementation behind the
// !noeta build tag and a disabled one behind noeta.
//
// Run it inside the application's module:
//
//	go run github.com/i-ebraheem/go-eta/cmd/eta-init -kind invoice|receipt|both -dir internal/taxauthority
//
// It only writes files: it runs no command and changes no go.mod.
package main

import (
	"bytes"
	"embed"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"
)

//go:embed templates/*.tmpl
var templates embed.FS

var files = []string{"port.go", "eta_on.go", "store_on.go", "eta_off.go"}

type data struct {
	Package          string
	Invoice, Receipt bool
}

func main() {
	wd, err := os.Getwd()
	if err == nil {
		err = run(os.Args[1:], wd, os.Stdout)
	}
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "eta-init:", err)
		os.Exit(1)
	}
}

// run is main with the working directory and output given.
func run(args []string, wd string, out io.Writer) error {
	flags := flag.NewFlagSet("eta-init", flag.ContinueOnError)
	kind := flags.String("kind", "", "invoice, receipt or both")
	dir := flags.String("dir", "", "directory of the new package, inside this module")
	if err := flags.Parse(args); err != nil {
		return err
	}
	d := data{Invoice: *kind == "invoice" || *kind == "both", Receipt: *kind == "receipt" || *kind == "both"}
	if !d.Invoice && !d.Receipt {
		return errors.New("-kind must be invoice, receipt or both")
	}
	if *dir == "" || flags.NArg() > 0 {
		return errors.New("usage: eta-init -kind invoice|receipt|both -dir internal/taxauthority")
	}
	target, err := resolve(wd, *dir)
	if err != nil {
		return err
	}
	d.Package = filepath.Base(target)
	if err := checkExisting(target, d.Package); err != nil {
		return err
	}
	// Render everything before writing anything.
	rendered := map[string][]byte{}
	for _, name := range files {
		if rendered[name], err = render(name, d); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	for i, name := range files {
		if err := create(filepath.Join(target, name), rendered[name]); err != nil {
			for _, done := range files[:i] {
				_ = os.Remove(filepath.Join(target, done))
			}
			return err
		}
	}
	for _, name := range files {
		fmt.Fprintln(out, "wrote", filepath.Join(*dir, name))
	}
	fmt.Fprintf(out, `
Next steps:
  1. go get github.com/i-ebraheem/go-eta@latest && go mod tidy
  2. Add your ETA tables or columns in ordinary migrations, outside the build tag.
  3. Put your database handle in Deps (port.go) and fill in store_on.go.
  4. Insert ETA rows inside your own transactions.
  5. Call %s.New with the customer's settings (off by default) and run the queue on a schedule.
  6. Build with -tags noeta to leave ETA out.
`, d.Package)
	return nil
}

// moduleRoot is the nearest directory at or above dir holding a go.mod.
func moduleRoot(dir string) (string, bool) {
	for {
		if info, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil && !info.IsDir() {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// real resolves the symbolic links in the part of path that exists.
func real(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("%s is a broken link", path)
	}
	parent, err := real(filepath.Dir(path))
	return filepath.Join(parent, filepath.Base(path)), err
}

// resolve turns dir into an absolute path that names a package of wd's module.
func resolve(wd, dir string) (string, error) {
	wd, err := real(wd)
	if err != nil {
		return "", err
	}
	root, ok := moduleRoot(wd)
	if !ok {
		return "", errors.New("no go.mod here or above: run eta-init inside your module")
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(wd, dir)
	}
	target, err := real(filepath.Clean(dir))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("-dir must be a directory below the module root %s", root)
	}
	if inner, _ := moduleRoot(target); inner != root {
		return "", fmt.Errorf("-dir belongs to another module, %s", inner)
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, p := range parts {
		if strings.HasPrefix(p, ".") || strings.HasPrefix(p, "_") || p == "testdata" || p == "vendor" {
			return "", fmt.Errorf("the go command ignores or reserves directories named %q", p)
		}
	}
	name := parts[len(parts)-1]
	// A package named init cannot be imported.
	if !token.IsIdentifier(name) || name == "main" || name == "init" || types.Universe.Lookup(name) != nil {
		return "", fmt.Errorf("%q is not usable as a package name", name)
	}
	return target, nil
}

// checkExisting refuses to overwrite, or to join a package of another name.
func checkExisting(dir, pkg string) error {
	for _, name := range files {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return err
			}
			return fmt.Errorf("%s already exists", filepath.Join(dir, name))
		}
	}
	// Not filepath.Glob: brackets in dir would be read as a pattern.
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.PackageClauseOnly)
		if err != nil {
			return err
		}
		if strings.TrimSuffix(f.Name.Name, "_test") != pkg {
			return fmt.Errorf("%s is in package %s, not %s", path, f.Name.Name, pkg)
		}
	}
	return nil
}

func render(name string, d data) ([]byte, error) {
	t, err := template.ParseFS(templates, "templates/"+name+".tmpl")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, d); err != nil {
		return nil, err
	}
	out, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

// create writes a new file, and removes it again if that fails part of the way.
func create(path string, content []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, os.Remove(path)) // this call created it
	}
	return nil
}
