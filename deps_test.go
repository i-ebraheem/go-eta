package eta_test

import (
	"os/exec"
	"strings"
	"testing"
)

// The packages a receipt-only application needs must not pull in certificate,
// Windows or decimal libraries. The standard library's own vendored copies
// (net/http brings vendor/golang.org/x/sys/cpu) do not count.
func TestLightDependencies(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command")
	}
	for _, goos := range []string{"linux", "windows"} {
		cmd := exec.Command("go", "list", "-deps", ".", "./queue", "./receipt")
		cmd.Env = append(cmd.Environ(), "GOOS="+goos)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, dep := range strings.Fields(string(out)) {
			if strings.HasPrefix(dep, "vendor/") {
				continue
			}
			for _, banned := range []string{"pkcs12", "golang.org/x/sys", "decimal", "go-eta/signer", "go-eta/cades"} {
				if strings.Contains(dep, banned) {
					t.Errorf("%s: depends on %s", goos, dep)
				}
			}
		}
	}
}
