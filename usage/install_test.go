package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The install script's one promise: once the new binary is in place, the
// install ends with a meter that answers, or restores the previous files and
// reports whether the previous meter answers. The stand-in service answers
// only when it is loaded and the binary it last started holds "good".

const (
	stubLaunchctl = `#!/bin/sh
echo "launchctl $*" >> "$STUB/calls"
case "$1" in
print) [ -f "$STUB/loaded" ] ;;
bootout)
  if [ -f "$STUB/fail-bootout" ]; then echo "Boot-out failed: Operation not permitted" >&2; exit 1; fi
  rm -f "$STUB/loaded" "$STUB/running" ;;
bootstrap)
  if [ -f "$STUB/fail-bootstrap" ]; then echo "Bootstrap failed: 5: Input/output error" >&2; exit 5; fi
  if [ -f "$STUB/reject-new-plist" ] && ! grep -q 'Previous meter configuration' "$3"; then
    echo "Bootstrap failed: Invalid property list" >&2; exit 5
  fi
  : > "$STUB/loaded"
  cp "$T3_USAGE_BIN" "$STUB/running" ;;
kickstart)
  [ -f "$STUB/loaded" ] || { echo "Could not find service" >&2; exit 113; }
  if [ -f "$STUB/fail-kickstart" ]; then echo "Kickstart failed: Operation not permitted" >&2; exit 1; fi
  cp "$T3_USAGE_BIN" "$STUB/running" ;;
esac
`
	// A binary holding "slow" says it is starting for four requests and then
	// answers in full; one holding "dies" says so twice and goes silent.
	stubCurl = `#!/bin/sh
[ -f "$STUB/loaded" ] && grep -q good "$STUB/running" || exit 7
if grep -q -e slow -e dies -e fails "$STUB/running"; then
  echo x >> "$STUB/requests"
  n=$(wc -l < "$STUB/requests")
  if grep -q dies "$STUB/running" && [ "$n" -gt 2 ]; then exit 7; fi
  if grep -q fails "$STUB/running"; then
    # Fails its replay: answers with the error, dies, and is started again.
    if [ $((n % 3)) -eq 0 ]; then exit 7; fi
    echo '{"pending":false,"starting":true,"replay_error":"disk I/O error"}'; exit 0
  fi
  if [ "$n" -le 4 ]; then echo '{"pending":false,"starting":true}'; exit 0; fi
fi
echo '{"pending":false}'
`
	stubSleep = "#!/bin/sh\nexit 0\n"
)

type installRun struct {
	stub, home, bin string
}

// newInstall sets up a stand-in machine: a binary holding bin, an optional
// previous binary, and a service that is loaded or not.
func newInstall(t *testing.T, bin, prev string, loaded bool) *installRun {
	t.Helper()
	t.Setenv("USER", "usage-test")
	t.Setenv("LAUNCHD_SKIP_LOAD", "0")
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
		r.write(t, filepath.Join(r.stub, "running"), prev)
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
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return 0, stderr.String()
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), stderr.String()
	}
	t.Fatal(err)
	return -1, ""
}

func (r *installRun) binary(t *testing.T) string {
	t.Helper()
	return readInstallFile(t, r.bin)
}

func readInstallFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (r *installRun) plist() string {
	return filepath.Join(r.home, "Library", "LaunchAgents", "com.marcelocantos.t3-usage.plist")
}

func (r *installRun) previousPlist(t *testing.T) string {
	t.Helper()
	r.renderPlist(t)
	old := readInstallFile(t, r.plist()) + "<!-- Previous meter configuration -->\n\n"
	r.write(t, r.plist(), old)
	return old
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

// The meter answers while it replays its history; the install waits it out.
func TestInstallWaitsForTheReplay(t *testing.T) {
	r := newInstall(t, "good-slow", "good-old", true)
	r.renderPlist(t)
	if code, out := r.install(t); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if got := r.binary(t); got != "good-slow" {
		t.Fatalf("binary = %q, want the new one kept", got)
	}
	if n := strings.Count(readInstallFile(t, filepath.Join(r.stub, "requests")), "x"); n != 5 {
		t.Fatalf("install finished after %d requests, want the first complete answer (5)", n)
	}
}

// The rollback waits out the previous meter's replay as the forward path does,
// and does not call it recovered on its first answer.
func TestRollbackWaitsForThePreviousMetersReplay(t *testing.T) {
	r := newInstall(t, "bad", "good-slow", true)
	r.renderPlist(t)
	code, out := r.install(t)
	if code == 0 || !strings.Contains(out, "answers again") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if n := strings.Count(readInstallFile(t, filepath.Join(r.stub, "requests")), "x"); n != 5 {
		t.Fatalf("rollback finished after %d requests, want the first complete answer (5)", n)
	}
}

// A previous meter that answers "starting" and never finishes is not recovered.
func TestRollbackDoesNotCallAStartingMeterRecovered(t *testing.T) {
	r := newInstall(t, "bad", "good-dies", true)
	r.renderPlist(t)
	code, out := r.install(t)
	if code == 0 || !strings.Contains(out, "could not recover") || strings.Contains(out, "answers again") {
		t.Fatalf("exit %d: %s", code, out)
	}
}

// A meter that fails its replay again and again answers with the error between
// lives. That ends the wait as soon as it comes back with it, not at the cap.
func TestInstallRestoresWhenTheReplayKeepsFailing(t *testing.T) {
	r := newInstall(t, "good-fails", "good-old", true)
	r.renderPlist(t)
	code, out := r.install(t)
	if code == 0 || !strings.Contains(out, "did not finish replaying") || !strings.Contains(out, "answers again") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if got := r.binary(t); got != "good-old" {
		t.Fatalf("binary = %q, want the previous one restored", got)
	}
}

// A meter that answers "starting" and then stops, because the replay failed,
// is not an installed meter.
func TestInstallRestoresWhenTheReplayFails(t *testing.T) {
	r := newInstall(t, "good-dies", "good-old", true)
	r.renderPlist(t)
	code, out := r.install(t)
	if code == 0 || !strings.Contains(out, "did not finish replaying") || !strings.Contains(out, "answers again") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if got := r.binary(t); got != "good-old" {
		t.Fatalf("binary = %q, want the previous one restored", got)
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

func TestInstallReportsRecoveryWhenKickstartIsRefusedButPreviousMeterAnswers(t *testing.T) {
	r := newInstall(t, "bad", "good-old", true)
	r.renderPlist(t)
	old := readInstallFile(t, r.plist())
	r.write(t, filepath.Join(r.stub, "fail-kickstart"), "")

	code, stderr := r.install(t)
	if code == 0 || !strings.Contains(stderr, "Kickstart failed: Operation not permitted") {
		t.Errorf("want the kickstart error on stderr and a nonzero exit, got %d: %s", code, stderr)
	}
	r.checkRollback(t, old, stderr)
}

func TestInstallReportsNoRecoveryWhenKickstartIsRefusedAndMeterIsSilent(t *testing.T) {
	r := newInstall(t, "bad", "good-old", true)
	r.renderPlist(t)
	r.write(t, filepath.Join(r.stub, "running"), "unresponsive")
	r.write(t, filepath.Join(r.stub, "fail-kickstart"), "")

	code, stderr := r.install(t)
	if code == 0 || !strings.Contains(stderr, "could not recover") || strings.Contains(stderr, "answers again") {
		t.Errorf("want stderr to report the silent meter and a nonzero exit, got %d: %s", code, stderr)
	}
}

func TestInstallReportsHealthWhenThePreviousBinaryCannotBeRestored(t *testing.T) {
	r := newInstall(t, "bad", "good-old", true)
	r.renderPlist(t)
	r.write(t, filepath.Join(r.stub, "fail-kickstart"), "")
	if err := os.Remove(r.bin + ".prev"); err != nil {
		t.Fatal(err)
	}

	code, stderr := r.install(t)
	if code == 0 || !strings.Contains(stderr, "to restore") {
		t.Errorf("want the missing backup error and a nonzero exit, got %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "answers at") || !strings.Contains(stderr, "Rollback was incomplete") ||
		strings.Contains(stderr, "could not recover") || strings.Contains(stderr, "Rolled back to") {
		t.Errorf("want stderr to report the answering meter and the incomplete rollback: %s", stderr)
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
	if !strings.Contains(out, "could not recover") {
		t.Errorf("stderr does not report the silent meter: %s", out)
	}
	if _, err := os.Stat(r.plist()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("rollback left a new plist where none existed, stat error = %v", err)
	}
}

func TestInstallRestoresBeforeRenderingPlist(t *testing.T) {
	r := newInstall(t, "bad", "good-old", true)
	old := r.previousPlist(t)
	if err := os.Unsetenv("USER"); err != nil {
		t.Fatal(err)
	}
	code, stderr := r.install(t)
	if code == 0 || !strings.Contains(stderr, "USER") {
		t.Errorf("want the unset USER error and a nonzero exit, got %d: %s", code, stderr)
	}
	r.checkRollback(t, old, stderr)
}

func TestInstallRestoresPlistWhenLaunchctlRejectsNewPlist(t *testing.T) {
	r := newInstall(t, "good-new", "good-old", true)
	old := r.previousPlist(t)
	r.write(t, filepath.Join(r.stub, "reject-new-plist"), "")
	code, stderr := r.install(t)
	if code == 0 || !strings.Contains(stderr, "Invalid property list") {
		t.Errorf("want the bootstrap error and a nonzero exit, got %d: %s", code, stderr)
	}
	r.checkRollback(t, old, stderr)
}

func TestInstallReportsBootoutError(t *testing.T) {
	r := newInstall(t, "good-new", "good-old", true)
	old := r.previousPlist(t)
	r.write(t, filepath.Join(r.stub, "fail-bootout"), "")
	code, stderr := r.install(t)
	if code == 0 || !strings.Contains(stderr, "Boot-out failed: Operation not permitted") {
		t.Errorf("want the bootout error on stderr and a nonzero exit, got %d: %s", code, stderr)
	}
	r.checkRollback(t, old, stderr)
}

func TestInstallRestoresLoadedPlistWhenTheNewMeterDoesNotAnswer(t *testing.T) {
	r := newInstall(t, "bad", "good-old", true)
	old := r.previousPlist(t)
	code, stderr := r.install(t)
	if code == 0 {
		t.Error("an unhealthy install exited 0")
	}
	r.checkRollback(t, old, stderr)
	if got := strings.Count(callsOf(t, r), "launchctl bootstrap "); got != 2 {
		t.Errorf("bootstrap ran %d times, want new and previous plists loaded", got)
	}
}

func (r *installRun) checkRollback(t *testing.T, oldPlist, stderr string) {
	t.Helper()
	if got := r.binary(t); got != "good-old" {
		t.Errorf("binary = %q, want the previous one restored", got)
	}
	if got := readInstallFile(t, r.plist()); got != oldPlist {
		t.Error("rollback did not restore the exact previous plist bytes")
	}
	if !strings.Contains(stderr, "answers again") || strings.Contains(stderr, "could not recover") {
		t.Errorf("stderr does not say the rollback worked: %s", stderr)
	}
	if !r.has("loaded") || !r.has("running") {
		t.Error("rollback left the service stopped")
	} else if got := readInstallFile(t, filepath.Join(r.stub, "running")); got != "good-old" {
		t.Errorf("running binary = %q, want the previous meter", got)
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
