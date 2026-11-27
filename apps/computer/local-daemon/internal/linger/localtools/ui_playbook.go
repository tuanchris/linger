package localtools

import (
	"runtime"
	"strings"
)

// uiExecDescription returns the concise, always-on ui_exec tool description
// tailored to targetOS. Detailed OS-specific mechanics are injected lazily on
// the first ui_exec call (and reloaded on demand via ui.help('guide')) to keep
// non-UI turns lean and eliminate cross-OS prompt leakage.
func uiExecDescription(targetOS string) string {
	var desktopLine string
	switch targetOS {
	case "linux":
		desktopLine = "Linux desktop: call await ui.computer.get_window_state({}) to read the active window as numbered controls, then act with click_element(n), set_value(n, value), or run_actions; use ui.emit(await ui.computer.screenshot({})) for screenshot pixels."
	case "windows":
		desktopLine = "Windows desktop: discover and read a named window in one call: const r=await ui.computer.list_windows({app:appName}); const w=r.structuredContent.windows.find(x=>x.title===windowTitle); let v=await ui.window(w.pid,w.window_id).observe(); act with v=await v.click(role,name) or v.type(role,name,text) copying exact role/name from v.text. All input stays in the background."
	default:
		desktopLine = "macOS desktop: discover and read a named window in one call: const r=await ui.computer.list_windows({app:appName}); const w=r.structuredContent.windows.find(x=>x.title===windowTitle); let v=await ui.window(w.pid,w.window_id).observe(); act with v=await v.click(role,name) copying exact role/name from v.text."
	}
	return "Execute one async JavaScript body for the longest deterministic UI sequence supported by current evidence, then return the verified outcome. " +
		"Only plain data on global state persists across calls (never view objects); an uncaught error resets state, so catch expected failures. " +
		"Browser: let v=await ui.page(url) opens or reads a page; act with v.click(role,name), v.type(role,name,text), v.select(role,name,[value]), v.fill([{type,name,value},...]), or v.click('generic', exactVisibleText) for [cursor=pointer] rows. " +
		"For visual grids/canvases, capture a viewport frame (const f=await v.capture(); state.viewport=f._meta.viewportObservation; return f) then click in the next call via ui.page({viewportObservation:state.viewport}).clickAt(x,y,{visual:'always'}). " +
		desktopLine + " " +
		"The first ui_exec call returns the full OS-specific playbook in ui_guide; call ui.help('guide') after context compaction, or ui.help('computer'), ui.help('browser'), or ui.help() for method schemas. Never replay an unknown write."
}

// buildUIPlaybook builds the lazy, OS-scoped and surface-scoped playbook
// attached once to the first ui_exec reply and returned by ui.help('guide').
func buildUIPlaybook(targetOS string, hasBrowser, hasComputer bool) string {
	if targetOS == "" {
		targetOS = runtime.GOOS
	}
	var sections []string
	sections = append(sections, strings.TrimSpace(`
Core ui_exec workflow:
- Batch deterministic multi-step actions and bounded stage loops into one ui_exec script; return to the model only on completion, ambiguity, or visual judgment.
- Observation helpers include built-in settle waits; do not insert redundant sleeps between actions.
- Only plain values on global state persist across ui_exec calls (e.g. state.pid, state.window_id, state.viewport). Never store view handles in state; local variables do not persist across calls, and an uncaught throw resets state.
- Returning an observation or calling ui.emit(result) delivers retained images to the model in the same call. Inspect existing field values before retrying after an error, and never replay an action whose receipt status is unknown.
- Call await ui.help('guide') to reload this playbook after context compaction, or await ui.help('browser') / await ui.help('computer') for raw method schemas.
`))
	if hasBrowser {
		sections = append(sections, strings.TrimSpace(`
Browser surface (ui.page / ui.browser):
- Open or read the active page with let v = await ui.page(url) or let v = await ui.page(). Read v.text and chain v = await v.click(role, name), v.type(role, name, text), v.select(role, name, [value]), v.fill([{type, name, value}, ...]), or v.screenshot().
- Workspace HTML files open directly via ui.page('file:///...'); never start an ad-hoc HTTP server just to preview local workspace HTML.
- For interactive generic [ref=...] [cursor=pointer]: text rows, call v.click('generic', exactVisibleText) when the label is unique.
- For pixel-targeted grids or canvases, first capture a viewport screenshot: const f = await v.capture(); state.viewport = f._meta.viewportObservation; return f. Only a CSS viewport image delivered in a successful reply authorizes one coordinate click. In the next call, use const v = await ui.page({viewportObservation: state.viewport}); return await v.clickAt(x, y, {visual: 'always'}). If the viewport changed, capture again; if post-click readback fails, keep the confirmed click receipt and observe without replaying the click.
`))
	}
	if hasComputer {
		switch targetOS {
		case "windows":
			sections = append(sections, strings.TrimSpace(`
Windows desktop surface (ui.window / ui.computer, background-only):
- Discover and read a target window in one call: const r = await ui.computer.list_windows({app}); const matches = r.structuredContent.windows.filter(w => w.title === windowTitle); if (matches.length !== 1) return r.structuredContent.windows; let v = await ui.window(matches[0].pid, matches[0].window_id).observe().
- Copy the exact UIA role and name shown in v.text (e.g. Button, Edit, Document). Every named window action returns the updated full window tree.
- Background-only invariant: every input targets one window by pid and window_id in the background without stealing focus or moving the user's pointer. Never retry refused calls with foreground delivery or desktop scope.
- Owned modals and dialogs on Windows often open as a separate top-level HWND; if an expected dialog or popup does not appear inside the owner window's tree, call ui.computer.list_windows({app}) to locate the new window_id.
- If a minimized window is restored behind the user's foreground app, or if transient occlusion (such as StartMenuExperienceHost) interrupts a read, re-read the target window once before sending the next input.
- Visual click readback (visual: 'always' | 'if_changed') returns visual_status: 'unavailable' on Windows because the driver cannot verify unoccluded pixels; keep the click receipt and observe without replaying. Use get_window_state({pid, window_id, include_screenshot: true}) when a visual check is explicitly needed.
- Scrolling: on classic panes pass the scrollable pane's element_token to ui.computer.scroll; in background Chrome/Edge/Electron windows prefer get_window_state({pid, window_id, query}), scrollable container tokens, PageDown when accepted, or page pagination links.
- User-visible URLs: use ui.computer.open_url({url}) to open a page in the user's default browser. For watched or signed-in sites, read the humanlike-browse skill and use ui.computer.launch_app({agent_browser: true, urls: [homeURL]}) + ui.computer.report_blocker({kind, url}).
`))
		case "linux":
			sections = append(sections, strings.TrimSpace(`
Linux desktop surface (ui.computer, X11/AT-SPI):
- Read the active window first with await ui.computer.get_window_state({}). Prefer numbered controls via click_element({element: n}) and set_value({element: n, value}) over raw coordinates.
- Batch deterministic sequences (such as open_application followed by type_text and press_key) in one ui.computer.run_actions({actions: [...]}) call; it waits for launches and stops early if the active window changes unexpectedly.
- Use ui.emit(await ui.computer.screenshot({})) when the accessibility tree omits visual state; click/move/drag coordinates are screenshot pixels.
- Open apps with open_application and user-visible URLs with open_url. For watched or signed-in sites (best suited for unattended/Xvfb displays), read the humanlike-browse skill and use ui.computer.launch_app({agent_browser: true, urls: [homeURL]}) + ui.computer.report_blocker({kind, url}).
`))
		default:
			sections = append(sections, strings.TrimSpace(`
macOS desktop surface (ui.window / ui.computer):
- Discover and read a target window in one call: const r = await ui.computer.list_windows({app}); const matches = r.structuredContent.windows.filter(w => w.title === windowTitle); if (matches.length !== 1) return r.structuredContent.windows; let v = await ui.window(matches[0].pid, matches[0].window_id).observe().
- Copy the exact AX role and name shown in v.text (e.g. AXButton, AXTextField). Each named action returns the next observation.
- For same-window pixel verification after a named click, use v.click(role, name, {visual: 'always'}) or {visual: 'if_changed'} (which omits unchanged frames compared to the last frame delivered to the model). If visual_status is unavailable, keep the click receipt and observe without replaying.
- For Save/Open modal sheets, read the app's focused window with max_depth: 3; enter folder paths via cmd+shift+g rather than typing slashes into the file name field.
- For watched or signed-in sites, read the humanlike-browse skill and use ui.computer.launch_app({agent_browser: true, urls: [homeURL]}) + ui.computer.report_blocker({kind, url}); never send synthetic keys to the user's everyday Chrome (use setValue inside ui.computer.run_script).
`))
		}
	}
	return strings.Join(sections, "\n\n")
}
