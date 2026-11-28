//go:build darwin

package localtools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWindowShareWatcherMultiWindowAndStopControls(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "commands.log")
	scriptPath := filepath.Join(t.TempDir(), "fake-window-share.sh")
	script := `#!/bin/sh
while IFS= read -r line; do
  printf '%s\n' "$line" >> "` + logPath + `"
  case "$line" in
    *watch*99*)
      printf '{"stopped_by_user":99,"pid":202,"bundle_id":"com.apple.Safari"}\n'
      ;;
    *stop_all*)
      printf '{"stopped_by_user":77,"pid":303,"bundle_id":"com.apple.finder"}\n'
      ;;
  esac
done
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan windowShareStoppedEvent, 2)
	watcher := newWindowShareWatcher(scriptPath, func(event windowShareStoppedEvent) {
		stopped <- event
	})
	defer watcher.close()

	// Multi-window watch keeps both windows active simultaneously without stopping the first.
	watcher.watchWindow(42, 101, "Notes", "com.apple.Notes")
	watcher.watchWindow(43, 101, "Notes", "com.apple.Notes")
	watcher.watchWindow(99, 202, "Safari", "com.apple.Safari")

	select {
	case got := <-stopped:
		if got.WindowID != 99 || got.PID != 202 || got.BundleID != "com.apple.Safari" {
			t.Fatalf("stopped event = %+v, want window 99 pid 202 com.apple.Safari", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for stopped_by_user callback")
	}

	watcher.stopApp("com.apple.Notes", 101)
	watcher.watchWindow(77, 303, "Finder", "com.apple.finder")
	watcher.stopAll()
	select {
	case got := <-stopped:
		if got.WindowID != 77 {
			t.Fatalf("stop_all ack = %+v, want window 77", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for fake helper to flush stop_all")
	}
	watcher.close()

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 6 {
		t.Fatalf("commands (%d) = %q, want 6 commands", len(lines), lines)
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first["watch"] != float64(42) || first["pid"] != float64(101) || first["app_name"] != "Notes" || first["bundle_id"] != "com.apple.Notes" {
		t.Fatalf("first command = %v", first)
	}
	// Second window must not stop window 42.
	if strings.Contains(lines[1], `"stop"`) {
		t.Fatalf("second command unexpectedly stopped previous window: %q", lines[1])
	}
	if !strings.Contains(lines[3], `"stop_app"`) || !strings.Contains(lines[3], `"com.apple.Notes"`) {
		t.Fatalf("fourth command = %q, want stop_app for com.apple.Notes", lines[3])
	}
	if lines[5] != `{"stop_all":true}` {
		t.Fatalf("sixth command = %q, want stop_all", lines[5])
	}
}

func TestDiscoverWindowShareHelperPrefersAppBundle(t *testing.T) {
	dir := t.TempDir()
	sibling := filepath.Join(dir, "linger-window-share")
	if err := os.WriteFile(sibling, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := discoverWindowShareHelperInDir(dir); got != sibling {
		t.Fatalf("fallback helper = %q, want %q", got, sibling)
	}
	bundled := filepath.Join(dir, "LingerWindowShare.app", "Contents", "MacOS", "linger-window-share")
	if err := os.MkdirAll(filepath.Dir(bundled), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundled, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := discoverWindowShareHelperInDir(dir); got != bundled {
		t.Fatalf("preferred helper = %q, want %q", got, bundled)
	}
}

// TestWindowShareWatcherCloseHasNoWaitRace starts a tiny helper script and
// closes the watcher concurrently while watch/stop calls run, verifying under
// -race that cmd.Wait is called only once in readLoop.
func TestWindowShareWatcherCloseHasNoWaitRace(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "fake-window-share.sh")
	script := "#!/bin/sh\nwhile IFS= read -r line; do :; done\n"
	if err := os.WriteFile(helper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	watcher := newWindowShareWatcher(helper, nil)
	watcher.watchWindow(42, 100, "Notes", "com.apple.Notes")

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		watcher.watchWindow(43, 100, "Notes", "com.apple.Notes")
		watcher.stopWindow(43)
		watcher.stopAll()
	}()
	go func() {
		defer wg.Done()
		watcher.close()
	}()
	wg.Wait()
	// Repeated close is a safe no-op.
	watcher.close()
}
