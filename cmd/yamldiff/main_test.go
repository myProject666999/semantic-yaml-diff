package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// secretLiteral is the password literal used by the redaction tests. It must
// never appear on stdout or stderr of the diff command.
const secretLiteral = "Zz-secret-literal-7f3a9c2e-pw"

func writeTemp(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	rc := run(args, &stdout, &stderr)
	return rc, stdout.String(), stderr.String()
}

func TestCLIDiffExitCodesAndLines(t *testing.T) {
	dir := t.TempDir()
	old := writeTemp(t, dir, "old.yaml", "a: 1\nb:\n  - x\n")
	newSame := writeTemp(t, dir, "same.yaml", "a: 1\nb:\n  - x\n")
	newDiff := writeTemp(t, dir, "new.yaml", "a: 2\nb:\n  - x\n")
	bad := writeTemp(t, dir, "bad.yaml", "a: [unclosed\n")

	rc, out, errOut := runCLI(t, old, newSame)
	if rc != 0 || out != "" || errOut != "" {
		t.Fatalf("identical: rc=%d out=%q err=%q", rc, out, errOut)
	}

	rc, out, errOut = runCLI(t, old, newDiff)
	if rc != 1 {
		t.Fatalf("diff rc=%d, want 1; stderr=%s", rc, errOut)
	}
	if !strings.Contains(out, "变更 [change] a: 1 -> 2") {
		t.Fatalf("unexpected diff line: %q", out)
	}
	if errOut != "" {
		t.Fatalf("unexpected stderr: %q", errOut)
	}

	rc, _, errOut = runCLI(t, old, bad)
	if rc != 2 {
		t.Fatalf("parse error rc=%d, want 2", rc)
	}
	if !strings.Contains(errOut, "line") || !strings.Contains(errOut, "column") {
		t.Fatalf("error missing position: %q", errOut)
	}

	rc, _, errOut = runCLI(t, filepath.Join(dir, "missing.yaml"), newDiff)
	if rc != 2 || !strings.Contains(errOut, "cannot read old file") {
		t.Fatalf("missing file: rc=%d err=%q", rc, errOut)
	}

	rc, _, _ = runCLI(t, "only-one-arg")
	if rc != 2 {
		t.Fatalf("bad argc rc=%d, want 2", rc)
	}

	rc, helpOut, _ := runCLI(t, "--help")
	if rc != 0 || !strings.Contains(helpOut, "yamldiff") || !strings.Contains(helpOut, "--key") {
		t.Fatalf("help rc=%d out=%q", rc, helpOut)
	}
}

func TestCLIDuplicateWarningOnStderrKeepsExitCode(t *testing.T) {
	dir := t.TempDir()
	old := writeTemp(t, dir, "old.yaml", "items:\n  - name: db\n  - name: db\n")
	new := writeTemp(t, dir, "new.yaml", "items:\n  - name: db\n")
	rc, out, errOut := runCLI(t, old, new)
	if rc != 1 {
		t.Fatalf("rc=%d want 1", rc)
	}
	if !strings.Contains(errOut, "warning [key-fallback] items") {
		t.Fatalf("expected fallback warning on stderr, got %q", errOut)
	}
	if !strings.Contains(out, "删除 [delete] items[1]") {
		t.Fatalf("expected index delete line on stdout, got %q", out)
	}
}

func TestCLISecretLiteralAbsentFromStdoutAndStderr(t *testing.T) {
	dir := t.TempDir()
	old := writeTemp(t, dir, "sec-old.yaml",
		"password: "+secretLiteral+"\ntoken: tok-"+secretLiteral+"\n")
	new := writeTemp(t, dir, "sec-new.yaml",
		"password: "+secretLiteral+"-rotated\ntoken: tok-"+secretLiteral+"-rotated\n")

	rc, out, errOut := runCLI(t, old, new)
	if rc != 1 {
		t.Fatalf("rc=%d", rc)
	}
	combined := out + "\n" + errOut
	if strings.Contains(combined, secretLiteral) {
		t.Fatalf("secret literal leaked into CLI output:\nstdout:\n%s\nstderr:\n%s", out, errOut)
	}
	if !strings.Contains(out, "password: <redacted> -> <redacted>") {
		t.Fatalf("password line not redacted: %q", out)
	}
	if !strings.Contains(out, "token: <redacted> -> <redacted>") {
		t.Fatalf("token line not redacted: %q", out)
	}

	// JSON mode must be redacted too.
	rc, outJSON, errJSON := runCLI(t, "--json", old, new)
	if rc != 1 {
		t.Fatalf("json rc=%d", rc)
	}
	if strings.Contains(outJSON+errJSON, secretLiteral) {
		t.Fatalf("secret leaked in JSON mode:\n%s\n%s", outJSON, errJSON)
	}
	if !strings.Contains(outJSON, redactedToken) {
		t.Fatalf("JSON output missing redaction: %s", outJSON)
	}
}

const redactedToken = "<redacted>"

func TestCLIApplySubcommandAndAtomicOutput(t *testing.T) {
	dir := t.TempDir()
	old := writeTemp(t, dir, "old.yaml", "containers:\n  # web note\n  - name: web\n    port: 080\n")
	new := writeTemp(t, dir, "new.yaml", "containers:\n  - name: web\n    port: 80\n")
	out := filepath.Join(dir, "merged.yaml")

	rc, outStdout, errOut := runCLI(t, "apply", old, new)
	if rc != 0 {
		t.Fatalf("apply stdout mode rc=%d err=%s", rc, errOut)
	}
	if !strings.Contains(outStdout, "# web note") || !strings.Contains(outStdout, "port: 80") {
		t.Fatalf("apply stdout missing transport/new spelling:\n%s", outStdout)
	}

	rc, _, errOut = runCLI(t, "apply", old, new, out)
	if rc != 0 {
		t.Fatalf("apply file mode rc=%d err=%s", rc, errOut)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "# web note") {
		t.Fatalf("output file missing comment:\n%s", got)
	}

	// Parse failure must leave the existing output file untouched.
	badNew := writeTemp(t, dir, "bad-new.yaml", "a: [broken\n")
	sentinel := []byte("untouched-output")
	if err := os.WriteFile(out, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	rc, _, errOut = runCLI(t, "apply", old, badNew, out)
	if rc != 2 {
		t.Fatalf("apply bad input rc=%d want 2; err=%s", rc, errOut)
	}
	got, _ = os.ReadFile(out)
	if string(got) != string(sentinel) {
		t.Fatalf("output file changed after parse failure: %q", got)
	}
}

// TestCompiledBinaryEndToEnd builds the actual cmd/yamldiff entry with the
// local Go toolchain and exercises it as an external process, including the
// password-literal scan of both streams.
func TestCompiledBinaryEndToEnd(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not available")
	}
	_, thisFile, _, _ := runtime.Caller(0)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	bin := filepath.Join(t.TempDir(), "yamldiff")
	build := exec.Command(goBin, "build", "-o", bin, "./cmd/yamldiff")
	build.Dir = repoRoot
	var buildErr bytes.Buffer
	build.Stderr = &buildErr
	if err := build.Run(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, buildErr.String())
	}

	dir := t.TempDir()
	old := writeTemp(t, dir, "old.yaml", "spec:\n  containers:\n    - name: web # web desc\n      port: 080\n    - name: sidecar\n      port: 8080\n")
	new := writeTemp(t, dir, "new.yaml", "spec:\n  containers:\n    - name: sidecar\n      port: 8080\n    - name: web\n      port: 80\n")

	cmd := exec.Command(bin, old, new)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// Exit code 1 is expected when changes exist; anything else is failure.
		if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 1 {
			t.Fatalf("binary run error: %v stderr=%s", err, stderr.String())
		}
	}
	out := stdout.String()
	if !strings.Contains(out, "移动 [move] spec.containers[name=sidecar]") {
		t.Fatalf("binary output missing move line:\n%s\nstderr:\n%s", out, stderr.String())
	}
	if strings.Contains(out, "port") && strings.Contains(out, "80") {
		// The move line must not include the port change because 080==80.
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "[move]") && strings.Contains(line, "port") {
				t.Fatalf("move line must not report port: %s", line)
			}
		}
	}

	// Secret scan through the compiled binary.
	secOld := writeTemp(t, dir, "sec-old.yaml", "password: "+secretLiteral+"\n")
	secNew := writeTemp(t, dir, "sec-new.yaml", "password: "+secretLiteral+"-x\n")
	cmd2 := exec.Command(bin, secOld, secNew)
	var so, se bytes.Buffer
	cmd2.Stdout = &so
	cmd2.Stderr = &se
	_ = cmd2.Run()
	combined := so.String() + se.String()
	if strings.Contains(combined, secretLiteral) {
		t.Fatalf("compiled binary leaked secret:\nstdout=%s\nstderr=%s", so.String(), se.String())
	}
	if !strings.Contains(so.String(), redactedToken) {
		t.Fatalf("compiled binary did not redact: %s", so.String())
	}

	// No-diff exits 0.
	cmd3 := exec.Command(bin, old, old)
	if err := cmd3.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() != 0 {
			t.Fatalf("identical inputs should exit 0, got %d", exitErr.ExitCode())
		}
	}
	// Bad input exits 2.
	bad := writeTemp(t, dir, "bad.yaml", "a: &x\n")
	cmd4 := exec.Command(bin, bad, new)
	err = cmd4.Run()
	if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("bad input should exit 2, got %v", err)
	}
}
