package localtools

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPickWindowsAgentBrowserRespectsDefaultProgIDAndSelectors(t *testing.T) {
	root := t.TempDir()
	localApp := filepath.Join(root, "Local")
	prog86 := filepath.Join(root, "PF86")
	prog64 := filepath.Join(root, "PF64")

	chromePath := filepath.Join(localApp, "Google", "Chrome", "Application", "chrome.exe")
	edgePath := filepath.Join(prog86, "Microsoft", "Edge", "Application", "msedge.exe")
	firefoxPath := filepath.Join(prog64, "Mozilla Firefox", "firefox.exe")
	for _, p := range []string{chromePath, edgePath, firefoxPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("exe"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{
		"LOCALAPPDATA=" + localApp,
		"PROGRAMFILES(X86)=" + prog86,
		"PROGRAMFILES=" + prog64,
	}

	gotEdge, err := pickWindowsAgentBrowser("", env, "MSEdgeHTM")
	if err != nil || gotEdge.Name != "Edge" || gotEdge.Executable != edgePath {
		t.Fatalf("default MSEdgeHTM picked %+v err=%v", gotEdge, err)
	}
	gotChrome, err := pickWindowsAgentBrowser("", env, "ChromeHTML")
	if err != nil || gotChrome.Name != "Chrome" || gotChrome.Executable != chromePath {
		t.Fatalf("default ChromeHTML picked %+v err=%v", gotChrome, err)
	}
	gotFirefox, err := pickWindowsAgentBrowser("org.mozilla.firefox", env, "MSEdgeHTM")
	if err != nil || gotFirefox.Name != "Firefox" || gotFirefox.Executable != firefoxPath {
		t.Fatalf("explicit firefox picked %+v err=%v", gotFirefox, err)
	}

	// Verify command-line flags never expose remote debugging.
	chromeArgs := windowsAgentBrowserArgs(gotChrome, "Profile 2", "https://example.com/")
	if !slices.Contains(chromeArgs, "--disable-backgrounding-occluded-windows") ||
		!slices.Contains(chromeArgs, "--profile-directory=Profile 2") ||
		!slices.Contains(chromeArgs, "--new-window") {
		t.Fatalf("unexpected chrome args: %v", chromeArgs)
	}
	for _, arg := range chromeArgs {
		if strings.Contains(arg, "remote-debugging") {
			t.Fatalf("forbidden CDP flag in args: %v", chromeArgs)
		}
	}
	ffArgs := windowsAgentBrowserArgs(gotFirefox, "", "https://example.com/")
	if !slices.Equal(ffArgs, []string{"--new-window", "https://example.com/"}) {
		t.Fatalf("unexpected firefox args: %v", ffArgs)
	}

	// Verify Local State last_used profile parsing.
	userData := filepath.Join(localApp, "Google", "Chrome", "User Data")
	if err := os.MkdirAll(userData, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userData, "Local State"), []byte(`{"profile":{"last_used":"Profile 3"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if prof := windowsBrowserLastUsedProfile(userData); prof != "Profile 3" {
		t.Fatalf("profile=%q, want Profile 3", prof)
	}

	// Verify window matching uses process/app name only, never window title.
	editorWin := listedWindowWithPID{
		listedWindow: listedWindow{AppName: "Code", Title: "agent_chrome.go - Visual Studio Code"},
		App:          "Code.exe",
	}
	chromeWin := listedWindowWithPID{
		listedWindow: listedWindow{AppName: "Google Chrome", Title: "New Tab"},
		App:          "chrome.exe",
	}
	if windowsMatchesBrowser(editorWin, gotChrome) {
		t.Fatal("windowsMatchesBrowser matched an editor window by title")
	}
	if !windowsMatchesBrowser(chromeWin, gotChrome) {
		t.Fatal("windowsMatchesBrowser failed to match chrome.exe")
	}
}

func TestLinuxAgentBrowserLaunchPacingBlockerAndSiteLock(t *testing.T) {
	pause := agentChromePause
	agentChromePause = func() time.Duration { return 0 }
	t.Cleanup(func() { agentChromePause = pause })

	binDir := t.TempDir()
	fakeChrome := filepath.Join(binDir, "chromium")
	if err := os.WriteFile(fakeChrome, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var launchedExe string
	var launchedArgs []string
	origLaunch := linuxAgentBrowserLaunch
	linuxAgentBrowserLaunch = func(exe string, args []string, _ []string) error {
		launchedExe = exe
		launchedArgs = slices.Clone(args)
		return nil
	}
	t.Cleanup(func() { linuxAgentBrowserLaunch = origLaunch })

	m := &Manager{
		options: Options{StateDirectory: t.TempDir()},
		env:     []string{"PATH=" + binDir},
	}
	op := &operation{manager: m}

	// Non-homepage URL is refused before launching anything.
	if _, err := op.launchLinuxAgentBrowser(t.Context(), json.RawMessage(`{"agent_browser":true,"urls":["https://www.example.com/search?q=kettle"]}`)); !errors.Is(err, errNotSent) || !strings.Contains(err.Error(), "COMPUTER_HOME_PAGE_ONLY") {
		t.Fatalf("expected COMPUTER_HOME_PAGE_ONLY, got %v", err)
	}
	if launchedExe != "" {
		t.Fatalf("browser launched despite homepage refusal: %s", launchedExe)
	}

	// Valid homepage launches without CDP and switches Operation to paced mode.
	raw, err := op.launchLinuxAgentBrowser(t.Context(), json.RawMessage(`{"agent_browser":true,"urls":["https://www.example.com/"]}`))
	if err != nil {
		t.Fatalf("launchLinuxAgentBrowser failed: %v", err)
	}
	if launchedExe == "" || !slices.Contains(launchedArgs, "--disable-backgrounding-occluded-windows") || !slices.Contains(launchedArgs, "--new-window") {
		t.Fatalf("unexpected launch: exe=%q args=%v", launchedExe, launchedArgs)
	}
	for _, arg := range launchedArgs {
		if strings.Contains(arg, "remote-debugging") {
			t.Fatalf("forbidden CDP flag in linux args: %v", launchedArgs)
		}
	}
	if !strings.Contains(string(raw), "unattended/Xvfb") || !op.linuxAgentBrowser {
		t.Fatalf("unexpected receipt or state: linuxAgentBrowser=%v raw=%s", op.linuxAgentBrowser, raw)
	}

	// Site-lock blocks Playwright/CDP browser_navigate AND open_url for the watched site.
	if err := op.refuseBrowserOnChromeSite("browser_navigate", json.RawMessage(`{"url":"https://www.example.com/item/1"}`)); err == nil || !strings.Contains(err.Error(), "COMPUTER_BROWSER_REFUSED") {
		t.Fatalf("expected site-lock on browser_navigate, got %v", err)
	}
	if err := op.refuseOtherBrowserOnChromeSite([]string{"https://sub.example.com/"}); !errors.Is(err, errNotSent) || !strings.Contains(err.Error(), "COMPUTER_BROWSER_REFUSED") {
		t.Fatalf("expected site-lock on open_url, got %v", err)
	}

	// Reporting a rate_limited blocker stops this task and puts the domain on cooldown for other tasks.
	if _, err := op.reportBlocker(json.RawMessage(`{"kind":"rate_limited","url":"https://www.example.com/feed"}`)); err != nil {
		t.Fatalf("reportBlocker failed: %v", err)
	}
	if _, err := op.paceAgentChrome(context.Background(), 1); !errors.Is(err, errNotSent) || !strings.Contains(err.Error(), "COMPUTER_SITE_BLOCKED") {
		t.Fatalf("expected COMPUTER_SITE_BLOCKED after report_blocker, got %v", err)
	}
	other := &operation{manager: m}
	if _, err := other.launchLinuxAgentBrowser(t.Context(), json.RawMessage(`{"agent_browser":true,"urls":["https://shop.example.com/"]}`)); !errors.Is(err, errNotSent) || !strings.Contains(err.Error(), "COMPUTER_SITE_COOLDOWN") {
		t.Fatalf("expected COMPUTER_SITE_COOLDOWN for other task, got %v", err)
	}
}

func TestWindowsListAllWindowsRejectsErrorsAndMissingList(t *testing.T) {
	runWithReply := func(t *testing.T, reply any) ([]listedWindowWithPID, error) {
		t.Helper()
		clientEnd, driverEnd := net.Pipe()
		client := &mcpClient{stdin: clientEnd, stdout: clientEnd, done: make(chan struct{}), pending: map[uint64]chan rpcReply{}, writeSlot: make(chan struct{}, 1)}
		go client.read()
		t.Cleanup(func() { _ = driverEnd.Close(); _ = clientEnd.Close(); <-client.done })
		go func() {
			dec, enc := json.NewDecoder(driverEnd), json.NewEncoder(driverEnd)
			var req struct{ ID uint64 }
			if dec.Decode(&req) == nil {
				_ = enc.Encode(map[string]any{"id": req.ID, "result": reply})
			}
		}()
		c := &cuaSession{client: client}
		return c.listAllWindows(t.Context())
	}

	if _, err := runWithReply(t, map[string]any{"isError": true, "structuredContent": map[string]any{"windows": []any{}}}); err == nil {
		t.Fatal("listAllWindows accepted isError=true")
	}
	if _, err := runWithReply(t, map[string]any{"structuredContent": map[string]any{}}); err == nil {
		t.Fatal("listAllWindows accepted missing windows array")
	}
	if wins, err := runWithReply(t, map[string]any{"structuredContent": map[string]any{"windows": []any{}}}); err != nil || len(wins) != 0 {
		t.Fatalf("listAllWindows rejected valid empty windows list: wins=%v err=%v", wins, err)
	}
}
