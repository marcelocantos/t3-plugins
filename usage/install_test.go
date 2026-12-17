package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The install script's one promise: once the new binary is in place, the
// install ends with a meter that answers, or with the previous binary back and
// a message saying why. These tests run launchd/install.sh against stand-ins for
// launchctl, curl and sleep (the live meter is never touched). The stand-in
// service answers only when it is loaded and the binary holds "good".

const (
	stubLaunchctl = `#!/bin/sh
echo "launchctl $*" >> "$STUB/calls"
case "$1" in
print) [ -f "$STUB/loaded" ] ;;
bootout) rm -f "$STUB/loaded" ;;
bootstrap)
  if [ -f "$STUB/fail-bootstrap" ]; then echo "Bootstrap failed: 5: Input/output error" >&2; exit 5; fi
  : > "$STUB/loaded" ;;
kickstart)
  [ -f "$STUB/loaded" ] || { echo "Could not find service" >&2; exit 113; } ;;
esac
`
	stubCurl  = "#!/bin/sh\n[ -f \"$STUB/loaded\" ] && grep -q good \"$T3_USAGE_BIN\"\n"
	stubSleep = "#!/bin/sh\nexit 0\n"
)

type installRun struct {
	stub, home, bin string
}

// newInstall sets up a stand-in machine: a binary holding bin, an optional
// previous binary, and a service that is loaded or not.
func newInstall(t *testing.T, bin, prev string, loaded bool) *installRun {
	t.Helper()
	root := t.TempDir()
	r := &installRun{stub: filepath.Join(root, "stub"), home: filepath.Join(root, "home"), bin: filepath.Join(root, "bin", "t3-usage")}
	for _, d := range []string{r.stub, r.home, filepath.Dir(r.bin)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"launchctl": stubLaunchctl, "curl": stubCurl, "sleep": stubSleep} {
		if err := os.WriteFile(filepath.Join(r.stub, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.write(t, r.bin, bin)
	if prev != "" {
		r.write(t, r.bin+".prev", prev)
	}
	if loaded {
		r.write(t, filepath.Join(r.stub, "loaded"), "")
	}
	return r
}

func (r *installRun) write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// install runs the script and returns its exit status and stderr.
func (r *installRun) install(t *testing.T, extraEnv ...string) (int, string) {
	t.Helper()
	cmd := exec.Command("bash", "launchd/install.sh")
	cmd.Env = append(os.Environ(),
		"PATH="+r.stub+":"+os.Getenv("PATH"), "STUB="+r.stub, "HOME="+r.home,
		"T3_USAGE_BIN="+r.bin, "T3_USAGE_HEALTH_URL=http://stand-in/api/plan-usage")
	cmd.Env = append(cmd.Env, extraEnv...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), string(out)
	}
	t.Fatal(err)
	return -1, ""
}

func (r *installRun) binary(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(r.bin)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (r *installRun) has(name string) bool {
	_, err := os.Stat(filepath.Join(r.stub, name))
	return err == nil
}

// renderPlist leaves the installed plist as the script would render it, so a
// loaded service has an unchanged plist.
func (r *installRun) renderPlist(t *testing.T) {
	t.Helper()
	if code, out := r.install(t, "LAUNCHD_SKIP_LOAD=1"); code != 0 {
		t.Fatalf("render: %d %s", code, out)
	}
}

func TestInstallSucceedsWhenTheNewMeterAnswers(t *testing.T) {
	r := newInstall(t, "good-new", "good-old", true)
	r.renderPlist(t)
	if code, out := r.install(t); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if got := r.binary(t); got != "good-new" {
		t.Fatalf("binary = %q, want the new one kept", got)
	}
	if strings.Contains(callsOf(t, r), "bootout") {
		t.Fatal("an unchanged plist must be restarted in place, not unloaded")
	}
}

// The new meter starts but does not answer: the previous binary comes back.
func TestInstallRestoresWhenTheNewMeterDoesNotAnswer(t *testing.T) {
	r := newInstall(t, "bad", "good-old", true)
	r.renderPlist(t)
	code, out := r.install(t)
	if code == 0 {
		t.Fatal("a failed install exited 0")
	}
	if got := r.binary(t); got != "good-old" {
		t.Fatalf("binary = %q, want the previous one restored; output: %s", got, out)
	}
	if !strings.Contains(out, "answers again") {
		t.Fatalf("output does not say the rollback worked: %s", out)
	}
}

// The plist changed, so the install goes through bootout and bootstrap, and
// bootstrap fails: the job is left unloaded. The previous binary must still be
// restored, the bootstrap error must be said aloud, and the exit must be nonzero.
func TestInstallRestoresWhenBootstrapFails(t *testing.T) {
	r := newInstall(t, "bad", "good-old", true) // no rendered plist: it differs
	r.write(t, filepath.Join(r.stub, "fail-bootstrap"), "")
	code, out := r.install(t)
	if code == 0 {
		t.Fatal("a failed install exited 0")
	}
	if got := r.binary(t); got != "good-old" {
		t.Fatalf("binary = %q, want the previous one restored; output: %s", got, out)
	}
	if !strings.Contains(out, "Input/output error") {
		t.Fatalf("the bootstrap error was swallowed: %s", out)
	}
}

// A service that cannot be started at all and has no previous binary still
// ends loudly, naming what it could not restore.
func TestInstallSaysSoWhenThereIsNothingToRestore(t *testing.T) {
	r := newInstall(t, "bad", "", false)
	r.write(t, filepath.Join(r.stub, "fail-bootstrap"), "")
	code, out := r.install(t)
	if code == 0 || !strings.Contains(out, "No ") || !strings.Contains(out, "to restore") {
		t.Fatalf("exit %d, output: %s", code, out)
	}
}

func callsOf(t *testing.T, r *installRun) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.stub, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
