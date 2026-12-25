package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// app makes an empty module that uses this repository, resolvable offline.
func app(t *testing.T) string {
	t.Helper()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(repo, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	// go-eta's own requirements, so that nothing has to be looked up.
	requires := regexp.MustCompile(`(?m)^(require \(\n(.*\n)*?\)|require .*)$`).FindAllString(string(mod), -1)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/app\n\ngo 1.26.0\n\n"+
		"require github.com/i-ebraheem/go-eta v0.0.0\n\n"+strings.Join(requires, "\n\n")+
		"\n\nreplace github.com/i-ebraheem/go-eta => "+repo+"\n")
	write(t, filepath.Join(dir, "go.sum"), string(sum))
	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func goCommand(t *testing.T, dir, goos string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOPROXY=off", "GOSUMDB=off", "GOWORK=off", "GOFLAGS=-mod=mod",
		"GOTOOLCHAIN=local", "CGO_ENABLED=0")
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		t.Fatalf("GOOS=%s go %s: %v\n%s%s", goos, strings.Join(args, " "), err, errs.String(), out.String())
	}
	return out.String()
}

// serviceTest is run inside the generated package.
func serviceTest(invoices, receipts bool) string {
	var runs, issue string
	if invoices {
		runs += `	report, err := s.RunInvoices(ctx)
	check(t, s.Enabled(), report, err)
`
	}
	if receipts {
		runs += `	report2, err := s.RunReceipts(ctx)
	check(t, s.Enabled(), report2, err)
`
		issue = `	got, err := s.IssueReceipt(Sale{Number: "1", IssuedAt: time.Now(),
		Seller: Seller{RIN: "123456789", TradeName: "Shop", BranchCode: "0", DeviceSerial: "1", ActivityCode: "4772",
			Governate: "Cairo", RegionCity: "Nasr City", Street: "Street", BuildingNumber: "1"},
		Lines: []SaleLine{{InternalCode: "1", Description: "d", ItemType: "EGS", ItemCode: "c", UnitType: "EA",
			Quantity: "3", UnitPrice: "11.40", VATSubtype: "V009", VATRate: "14"}}})
	if s.Enabled() {
		if err != nil || len(got.UUID) != 64 || got.Total != "34.2" || !strings.Contains(got.QR, got.UUID) {
			t.Fatalf("receipt %+v %v", got, err)
		}
		_, err = s.IssueReceipt(Sale{Lines: []SaleLine{{Quantity: "x"}}})
		var problems ValidationError
		if !errors.As(err, &problems) {
			t.Fatalf("bad sale: %v", err)
		}
	} else if !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled receipt: %v", err)
	}
`
	}
	imports := `"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
`
	if receipts {
		imports += `	"time"
`
	}
	var creds string
	if invoices {
		creds += `		Invoice: InvoiceConfig{ClientID: "id", ClientSecret: "secret"},
`
	}
	if receipts {
		creds += `		Receipt: ReceiptConfig{ClientID: "id", ClientSecret: "secret", POSSerial: "1"},
`
	}
	return `package taxauthority

import (
	` + imports + `)

var _ = errors.Is
var _ = strings.Contains

// An enabled service reaches the unfinished store; a disabled one does nothing.
func check(t *testing.T, enabled bool, report Report, err error) {
	t.Helper()
	switch {
	case enabled && (err == nil || !strings.Contains(err.Error(), "not implemented")):
		t.Fatalf("enabled: %v", err)
	case !enabled && (err != nil || report.Sent != 0):
		t.Fatalf("disabled: %+v %v", report, err)
	}
}

func TestService(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	cfg := Config{
` + creds + `		Endpoints: Endpoints{Identity: server.URL, API: server.URL, Portal: server.URL},
	}
	ctx := context.Background()
	for _, enabled := range []bool{false, true} {
		cfg.Enabled = enabled
		s, err := New(cfg, Deps{})
		if err != nil || s.Enabled() != (enabled && Available) {
			t.Fatalf("New(enabled=%v): %v", enabled, err)
		}
		use(t, ctx, s)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("%d HTTP calls", calls.Load())
	}
}

func use(t *testing.T, ctx context.Context, s Service) {
` + runs + issue + `}
`
}

func TestGeneratedCode(t *testing.T) {
	if testing.Short() {
		t.Skip("builds generated modules")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command")
	}
	// The generated modules build with no network, from the module cache. A
	// fresh cache may still lack a dependency this platform has not needed, so
	// fetch this repository's own first, as any go test would.
	if out, err := exec.Command("go", "mod", "download").CombinedOutput(); err != nil {
		t.Fatalf("go mod download: %v\n%s", err, out)
	}
	for _, kind := range []string{"invoice", "receipt", "both"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			dir := app(t)
			if err := run([]string{"-kind", kind, "-dir", "internal/taxauthority"}, dir, io.Discard); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, "internal/taxauthority/service_test.go"),
				serviceTest(kind != "receipt", kind != "invoice"))
			if out, err := exec.Command("gofmt", "-l", filepath.Join(dir, "internal/taxauthority/port.go"),
				filepath.Join(dir, "internal/taxauthority/eta_on.go"), filepath.Join(dir, "internal/taxauthority/store_on.go"),
				filepath.Join(dir, "internal/taxauthority/eta_off.go")).Output(); err == nil && len(out) > 0 {
				t.Errorf("not gofmt'ed: %s", out)
			}
			for _, tags := range []string{"", "noeta"} {
				for _, goos := range []string{"linux", "windows"} {
					goCommand(t, dir, goos, "build", "-tags", tags, "./...")
					goCommand(t, dir, goos, "vet", "-tags", tags, "./...")
					deps := strings.Fields(goCommand(t, dir, goos, "list", "-tags", tags, "-deps", "./..."))
					uses := func(part string) bool {
						return slices.ContainsFunc(deps, func(d string) bool {
							return !strings.HasPrefix(d, "vendor/") && strings.Contains(d, part)
						})
					}
					switch {
					case tags == "noeta":
						if uses("go-eta") || uses("pkcs12") {
							t.Errorf("%s noeta build links go-eta: %v", goos, deps)
						}
					case !uses("go-eta/queue"):
						t.Errorf("%s build does not link go-eta", goos)
					case kind == "receipt" && (uses("go-eta/signer") || uses("go-eta/cades") || uses("pkcs12")):
						t.Errorf("%s receipt-only build links the signer", goos)
					}
				}
				goCommand(t, dir, runtime.GOOS, "test", "-count=1", "-tags", tags, "./...")
			}
			if kind != "receipt" {
				pinTest(t, filepath.Join(dir, "internal/taxauthority"))
				goCommand(t, dir, runtime.GOOS, "test", "-count=1", "./...")
			}
		})
	}
}

// pinTest replaces the unfinished store with one in memory and adds tests of
// what signer problems cost.
func pinTest(t *testing.T, pkg string) {
	t.Helper()
	if err := os.Remove(filepath.Join(pkg, "service_test.go")); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{"pin_store.go.txt": "store_on.go", "pin_test.go.txt": "pin_test.go"} {
		content, err := os.ReadFile(filepath.Join("testdata", from))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(pkg, to), string(content))
	}
}

func TestInitAndBracketsRefused(t *testing.T) {
	dir := app(t)
	if err := run([]string{"-kind", "invoice", "-dir", "internal/init"}, dir, io.Discard); err == nil {
		t.Error("a package named init accepted")
	}
	// Brackets in a parent are not a pattern when looking for other packages.
	write(t, filepath.Join(dir, "[x]/other/a.go"), "package something\n")
	if err := run([]string{"-kind", "invoice", "-dir", "[x]/other"}, dir, io.Discard); err == nil {
		t.Error("joined a package of another name")
	}
}

func TestRefusals(t *testing.T) {
	dir := app(t)
	write(t, filepath.Join(dir, "nested/go.mod"), "module example.com/nested\n")
	write(t, filepath.Join(dir, "taken/port.go"), "package taken\n")
	write(t, filepath.Join(dir, "other/a.go"), "package something\n")
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-kind", "invoice"}, {"-dir", "x"}, {"-kind", "other", "-dir", "x"}, {"-kind", "invoice", "-dir", "x", "extra"},
		{"-kind", "invoice", "-dir", "."}, {"-kind", "invoice", "-dir", "../x"}, {"-kind", "invoice", "-dir", outside},
		{"-kind", "invoice", "-dir", "link/x"}, {"-kind", "invoice", "-dir", "nested/x"},
		{"-kind", "invoice", "-dir", "tax-authority"}, {"-kind", "invoice", "-dir", "func"},
		{"-kind", "invoice", "-dir", "main"}, {"-kind", "invoice", "-dir", "string"}, {"-kind", "invoice", "-dir", "_x"},
		{"-kind", "invoice", "-dir", "testdata/x"}, {"-kind", "invoice", "-dir", "vendor/x"},
		{"-kind", "invoice", "-dir", "taken"}, {"-kind", "invoice", "-dir", "other"},
	} {
		if err := run(args, dir, io.Discard); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	if err := run([]string{"-kind", "invoice", "-dir", "x"}, outside, io.Discard); err == nil {
		t.Error("ran outside a module")
	}
	for _, left := range []string{"x", "taken/eta_on.go", "other/port.go"} {
		if _, err := os.Stat(filepath.Join(dir, left)); err == nil {
			t.Errorf("%s was written", left)
		}
	}
	// From a subdirectory, -dir is relative to it.
	write(t, filepath.Join(dir, "internal/keep"), "")
	var out bytes.Buffer
	if err := run([]string{"-kind", "receipt", "-dir", "tax"}, filepath.Join(dir, "internal"), &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "internal/tax/eta_off.go")); err != nil || !strings.Contains(out.String(), "go get ") {
		t.Errorf("%v %s", err, out.String())
	}
}
