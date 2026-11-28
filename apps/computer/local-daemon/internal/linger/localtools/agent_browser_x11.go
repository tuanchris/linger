package localtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type linuxAgentBrowser struct {
	Key        string
	Name       string
	Executable string
	Chromium   bool
}

// linuxAgentBrowserLaunch spawns executable with args on the current X11/Xvfb
// DISPLAY without remote debugging; replaced in unit tests.
var linuxAgentBrowserLaunch = func(executable string, args []string, env []string) error {
	cmd := exec.Command(executable, args...)
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func linuxFirefoxCandidates(env []string) []string {
	candidates := []string{"/usr/bin/firefox", "/snap/bin/firefox", "/usr/local/bin/firefox"}
	for _, folder := range filepath.SplitList(environmentValue(env, "PATH")) {
		if filepath.IsAbs(folder) {
			candidates = append(candidates, filepath.Join(folder, "firefox"))
		}
	}
	return candidates
}

func pickLinuxAgentBrowser(selector string, env []string) (linuxAgentBrowser, error) {
	chromePaths, _ := BrowserCandidates("linux", env)
	browsers := []linuxAgentBrowser{
		{Key: "linux.chrome", Name: "Chrome/Chromium", Executable: firstFile(chromePaths), Chromium: true},
		{Key: "linux.firefox", Name: "Firefox", Executable: firstFile(linuxFirefoxCandidates(env)), Chromium: false},
	}
	want := ""
	switch strings.ToLower(strings.TrimSpace(selector)) {
	case "", "auto":
	case "chrome", "chromium", "google-chrome", "com.google.chrome":
		want = "linux.chrome"
	case "firefox", "org.mozilla.firefox":
		want = "linux.firefox"
	default:
		return linuxAgentBrowser{}, errors.New("launch_app agent_browser on Linux accepts chrome, chromium, firefox, or none to pick the first installed browser")
	}
	for _, b := range browsers {
		if want != "" && b.Key != want {
			continue
		}
		if b.Executable != "" {
			return b, nil
		}
		if want != "" {
			return linuxAgentBrowser{}, fmt.Errorf("COMPUTER_BROWSER_UNAVAILABLE: %s is not installed on this Linux machine", b.Name)
		}
	}
	return linuxAgentBrowser{}, errors.New("COMPUTER_BROWSER_UNAVAILABLE: neither Chrome/Chromium nor Firefox was found; ask the user to install one")
}

func linuxAgentBrowserArgs(b linuxAgentBrowser, url string) []string {
	if !b.Chromium {
		return []string{"--new-window", url}
	}
	return []string{"--disable-backgrounding-occluded-windows", "--new-window", url}
}

// launchLinuxAgentBrowser opens a site's home page in an installed Linux
// browser with NO remote debugging port, enforces the shared anti-bot pacing,
// domain cooldown, and site-lock guardrails, and switches the Operation's
// Linux desktop inputs into paced mode.
func (op *operation) launchLinuxAgentBrowser(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		AgentBrowser bool     `json:"agent_browser"`
		BundleID     string   `json:"bundle_id"`
		Name         string   `json:"name"`
		URLs         []string `json:"urls"`
	}
	if json.Unmarshal(args, &params) != nil {
		return nil, fmt.Errorf("invalid launch_app arguments: %w", errNotSent)
	}
	if !params.AgentBrowser {
		return nil, fmt.Errorf("launch_app on Linux requires agent_browser: true; use open_application for general desktop apps: %w", errNotSent)
	}
	if len(params.URLs) != 1 {
		return nil, fmt.Errorf("launch_app agent_browser opens one site at a time; call it once for each site: %w", errNotSent)
	}
	url := strings.TrimSpace(params.URLs[0])
	site := siteOf(url)
	if site == "" {
		return nil, fmt.Errorf("launch_app agent_browser requires an http:// or https:// home page URL: %w", errNotSent)
	}
	if err := homePage(url); err != nil {
		return nil, err
	}
	selector := params.BundleID
	if selector == "" {
		selector = params.Name
	}
	b, err := pickLinuxAgentBrowser(selector, op.manager.env)
	if err != nil {
		return nil, err
	}
	if err := op.manager.coolingSite([]string{site}); err != nil {
		return nil, err
	}
	if err := op.claimAgentChrome(); err != nil {
		return nil, err
	}
	op.mu.Lock()
	op.addChromeSites([]string{site})
	op.linuxAgentBrowser = true
	op.mu.Unlock()
	if _, err := op.paceAgentChrome(ctx, 0); err != nil {
		return nil, err
	}

	launchArgs := linuxAgentBrowserArgs(b, url)
	env := op.manager.env
	if len(env) == 0 {
		env = os.Environ()
	}
	if err := linuxAgentBrowserLaunch(b.Executable, launchArgs, env); err != nil {
		return nil, fmt.Errorf("launch_app: start %s: %w", b.Name, err)
	}
	note := "Opened " + url + " in " + b.Name + " on Linux without remote debugging. Subsequent Linux desktop inputs in this task follow humanlike pacing, budgets, and site cooldowns. Note: Linux X11 routes inputs to the active window (well suited for unattended/Xvfb displays; on an interactive user desktop it cannot guarantee non-focus-stealing background browsing). Read the window with ui.computer.get_window_state({}) and call ui.computer.report_blocker({kind, url}) at once on any captcha, verification, sign-in wall, or rate limit."
	return json.Marshal(map[string]any{
		"content": []any{map[string]string{"type": "text", "text": note}},
		"structuredContent": map[string]any{
			"browser": b.Name,
			"url":     url,
			"note":    note,
		},
	})
}
