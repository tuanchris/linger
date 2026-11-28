package localtools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBrowserActionResultCarriesItsSnapshot(t *testing.T) {
	workspace := t.TempDir()
	output := filepath.Join(workspace, ".linger", "browser-output", "b87d595fb668b3ba")
	if err := os.MkdirAll(output, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) string {
		path := filepath.Join(output, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	saved := write("page-1.yml", "- button \"Organize\" [ref=e19]\n")
	other := write("page-2.yml", "other page\n")
	// Real files behind the links that point outside this directory.
	outside := []string{filepath.Join(workspace, ".linger", "browser-output", "0000000000000000", "page-2.yml"), filepath.Join(workspace, ".linger", "page.yml")}
	for _, path := range outside {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("outside\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(t.TempDir(), "secret.yml")
	link := filepath.Join(output, "page-3.yml")
	// On Windows a standard user can supply a one-use fixture: create a private
	// directory and secret.yml containing "secret\n", then have an administrator
	// create prepared-link.yml pointing to secret.yml. Set this variable to the
	// directory; the test moves the link into its own disposable workspace.
	if runtime.GOOS == "windows" && os.Getenv("LINGER_TEST_BROWSER_LINK_ROOT") != "" {
		root := os.Getenv("LINGER_TEST_BROWSER_LINK_ROOT")
		secret = filepath.Join(root, "secret.yml")
		prepared := filepath.Join(root, "prepared-link.yml")
		info, err := os.Lstat(prepared)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("fixture link: %v", err)
		}
		resolved, err := filepath.EvalSymlinks(prepared)
		if err != nil || !strings.EqualFold(resolved, secret) {
			t.Fatalf("fixture target=%q err=%v", resolved, err)
		}
		if err := os.Rename(prepared, link); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.WriteFile(secret, []byte("secret\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secret, link); err != nil {
			t.Fatal(err)
		}
	}
	inline := func(text string) string {
		result, _ := json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}})
		var reply struct {
			Content []struct{ Text string } `json:"content"`
		}
		if err := json.Unmarshal(inlineSnapshot(result, workspace, output), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Content[0].Text
	}

	got := inline("### Ran Playwright code\n```js\nawait page.click();\n```\n### Snapshot\n- [Snapshot](.linger/browser-output/b87d595fb668b3ba/page-1.yml)")
	if !strings.HasSuffix(got, "### Snapshot\n```yaml\n- button \"Organize\" [ref=e19]\n```") {
		t.Fatalf("snapshot was not inlined: %q", got)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatalf("the inlined snapshot file remains: %v", err)
	}
	// Only the link right under the Snapshot heading, to a regular file in
	// this Operation's directory, is replaced.
	for _, text := range []string{
		"### Result\n- [Snapshot](.linger/browser-output/b87d595fb668b3ba/page-2.yml)",
		"### Snapshot\n- [Snapshot](.linger/browser-output/0000000000000000/page-2.yml)",
		"### Snapshot\n- [Snapshot](.linger/browser-output/b87d595fb668b3ba/../../page.yml)",
		"### Snapshot\n- [Snapshot](.linger/browser-output/b87d595fb668b3ba/page-3.yml)",
	} {
		if got := inline(text); got != text {
			t.Fatalf("link changed: %q", got)
		}
	}
	for _, path := range append(outside, other) {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("a file behind a refused link was removed: %v", err)
		}
	}
	if data, err := os.ReadFile(secret); err != nil || string(data) != "secret\n" {
		t.Fatalf("linked target changed: %v", err)
	}
}

func TestDetectBotWallStructuredURLsAndIframes(t *testing.T) {
	positive := []struct {
		name     string
		pageURL  string
		snapshot string
		family   string
	}{
		{
			name:    "cloudflare challenge host",
			pageURL: "https://challenges.cloudflare.com/turnstile/v0/api.js",
			family:  "cloudflare",
		},
		{
			name:    "cloudflare challenge path",
			pageURL: "https://shop.example.com/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1",
			family:  "cloudflare",
		},
		{
			name:    "google sorry index",
			pageURL: "https://www.google.com/sorry/index?continue=https://www.google.com/search",
			family:  "google",
		},
		{
			name:    "google regional sorry path",
			pageURL: "https://www.google.co.uk/sorry/?q=test",
			family:  "google",
		},
		{
			name:    "datadome geo host",
			pageURL: "https://geo.captcha-delivery.com/captcha/?initialCid=abc",
			family:  "datadome",
		},
		{
			name:    "datadome apex host",
			pageURL: "https://captcha-delivery.com/interstitial",
			family:  "datadome",
		},
		{
			name:    "perimeterx host",
			pageURL: "https://captcha.px-cdn.net/PX1234/captcha.js",
			family:  "perimeterx",
		},
		{
			name:    "perimeterx path",
			pageURL: "https://tickets.example.com/px/captcha?uuid=1",
			family:  "perimeterx",
		},
		{
			name:    "akamai challenge path",
			pageURL: "https://retail.example.com/_sec/cp_challenge/ak-challenge-2-0.htm",
			family:  "akamai",
		},
		{
			name:    "cloudflare iframe url inside snapshot",
			pageURL: "https://shop.example.com/checkout",
			snapshot: "### Snapshot\n```yaml\n" +
				"- main [ref=e1]:\n" +
				"  - iframe [ref=e2]:\n" +
				"    - /url: https://challenges.cloudflare.com/cdn-cgi/challenge-platform/h/g/turnstile\n" +
				"```",
			family: "cloudflare",
		},
		{
			name:    "datadome inline iframe src",
			pageURL: "https://store.example.com/item/1",
			snapshot: "### Snapshot\n```yaml\n" +
				"- iframe \"Challenge\" [ref=e2] [src=\"https://geo.captcha-delivery.com/captcha/?cid=1\"]\n" +
				"```",
			family: "datadome",
		},
		{
			name:    "akamai relative iframe url",
			pageURL: "https://retail.example.com/cart",
			snapshot: "### Snapshot\n```yaml\n" +
				"- iframe [ref=e4]:\n" +
				"  - /url: /_sec/cp_challenge/verify.html\n" +
				"```",
			family: "akamai",
		},
		{
			name:     "page url extracted from snapshot header",
			pageURL:  "",
			snapshot: "### Page\n- Page URL: https://www.google.com/sorry/index\n### Snapshot\n```yaml\n- document\n```",
			family:   "google",
		},
	}
	for _, tc := range positive {
		t.Run(tc.name, func(t *testing.T) {
			sig := detectBotWall(tc.pageURL, tc.snapshot)
			if sig == nil || !sig.Detected || sig.Family != tc.family || sig.RecommendedRoute != "humanlike_browse" {
				t.Fatalf("detectBotWall(%q, ...) = %+v, want family=%q recommended_route=humanlike_browse", tc.pageURL, sig, tc.family)
			}
		})
	}

	negative := []struct {
		name     string
		pageURL  string
		snapshot string
	}{
		{
			name:     "prose only must never trigger",
			pageURL:  "https://docs.example.com/security",
			snapshot: "### Snapshot\n```yaml\n- heading \"Verify you are human with Cloudflare CAPTCHA and sorry page\"\n```",
		},
		{
			name:    "lookalike google host rejected",
			pageURL: "https://google.evil.example.com/sorry/index",
		},
		{
			name:    "non-google sorry path rejected",
			pageURL: "https://example.com/sorry/index",
		},
		{
			name:    "regular hyperlink outside iframe must not trigger",
			pageURL: "https://blog.example.com/post",
			snapshot: "### Snapshot\n```yaml\n" +
				"- link \"Cloudflare docs\" [ref=e1]:\n" +
				"  - /url: https://challenges.cloudflare.com/docs\n" +
				"```",
		},
		{
			name:    "file url ignored",
			pageURL: "file:///tmp/_sec/cp_challenge/test.html",
		},
	}
	for _, tc := range negative {
		t.Run(tc.name, func(t *testing.T) {
			if sig := detectBotWall(tc.pageURL, tc.snapshot); sig != nil {
				t.Fatalf("unexpected bot wall detection for %s: %+v", tc.name, sig)
			}
		})
	}
}

func TestAnnotateBotWallPreservesMetaAndAppendsHint(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{
		"_meta": map[string]any{"viewportObservation": "obs-1"},
		"content": []map[string]string{
			{"type": "text", "text": "### Page\n- Page URL: https://shop.example.com/cdn-cgi/challenge-platform/h/b\n### Snapshot\n```yaml\n- document\n```"},
		},
	})
	annotated := annotateBotWall(raw)
	var reply struct {
		Meta struct {
			ViewportObservation string         `json:"viewportObservation"`
			BotWall             *botWallSignal `json:"bot_wall"`
		} `json:"_meta"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(annotated, &reply); err != nil {
		t.Fatalf("unmarshal annotated: %v", err)
	}
	if reply.Meta.ViewportObservation != "obs-1" {
		t.Fatalf("viewportObservation lost: %q", reply.Meta.ViewportObservation)
	}
	if reply.Meta.BotWall == nil || !reply.Meta.BotWall.Detected || reply.Meta.BotWall.Family != "cloudflare" || reply.Meta.BotWall.RecommendedRoute != "humanlike_browse" {
		t.Fatalf("unexpected bot_wall meta: %+v", reply.Meta.BotWall)
	}
	if len(reply.Content) != 2 || !strings.Contains(reply.Content[1].Text, "COMPUTER_BOT_WALL") || !strings.Contains(reply.Content[1].Text, "agent_browser: true") || !strings.Contains(reply.Content[1].Text, "report_blocker") {
		t.Fatalf("expected structured recovery hint, got content=%+v", reply.Content)
	}

	// Clean normal page stays unchanged.
	clean := json.RawMessage(`{"content":[{"type":"text","text":"### Page\n- Page URL: https://example.com/\n### Snapshot\n` + "```yaml" + `\n- heading \"Hello\"\n` + "```" + `"}]}`)
	if got := annotateBotWall(clean); string(got) != string(clean) {
		t.Fatalf("clean page modified: %s", got)
	}

	// Error replies are not annotated.
	errReply := json.RawMessage(`{"isError":true,"content":[{"type":"text","text":"- Page URL: https://www.google.com/sorry/index"}]}`)
	if got := annotateBotWall(errReply); string(got) != string(errReply) {
		t.Fatalf("error reply modified: %s", got)
	}
}
