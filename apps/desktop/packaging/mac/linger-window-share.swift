import AppKit
import CoreGraphics
import CoreMedia
import Foundation
import ScreenCaptureKit

// Multi-window macOS 14+ ScreenCaptureKit capture watcher and visual overlay helper.
//
// Reads JSON-line commands from stdin:
//   {"watch": 12345, "pid": 420, "app_name": "Notes", "bundle_id": "com.apple.Notes"}
//   {"watch": 12345}
//   {"stop": 12345}
//   {"stop_app": {"pid": 420, "bundle_id": "com.apple.Notes"}}
//   {"stop_all": true}
//
// Emits JSON-line notifications to stdout:
//   {"stopped_by_user": 12345, "pid": 420, "bundle_id": "com.apple.Notes"}
//
// Holding an SCStream per controlled window displays macOS's native multi-window
// ScreenCaptureKit popover with left/right switching, crisp previews, and native
// "Stop Sharing" (delivering SCStreamError.userStopped / -3817), while rendering
// a lightweight click-through Linger purple glowing border and top-left badge
// tracked directly above each controlled window.

private let userStoppedCode = -3817
private let overlayTrackInterval: TimeInterval = 0.12

private func emitJSON(_ payload: [String: Any]) {
    guard let data = try? JSONSerialization.data(withJSONObject: payload),
          var line = String(data: data, encoding: .utf8) else {
        return
    }
    line.append("\n")
    FileHandle.standardOutput.write(Data(line.utf8))
}

private struct OverlayPalette {
    let primary: NSColor
    let gradientTop: NSColor
    let gradientBottom: NSColor
    let glow: NSColor
    let halo: NSColor
    let shadowRim: NSColor

    static func forAppearance(_ appearance: NSAppearance) -> OverlayPalette {
        let isDark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        if isDark {
            // Exact dark-mode Linger purple tokens from tab-overlay.ts:
            // #B98EFF primary, #D2B4FF -> #A677F6 gradient, rgba(185, 142, 255, 0.34) glow.
            return OverlayPalette(
                primary: NSColor(srgbRed: 185.0 / 255.0, green: 142.0 / 255.0, blue: 255.0 / 255.0, alpha: 1.0),
                gradientTop: NSColor(srgbRed: 210.0 / 255.0, green: 180.0 / 255.0, blue: 255.0 / 255.0, alpha: 1.0),
                gradientBottom: NSColor(srgbRed: 166.0 / 255.0, green: 119.0 / 255.0, blue: 246.0 / 255.0, alpha: 1.0),
                glow: NSColor(srgbRed: 185.0 / 255.0, green: 142.0 / 255.0, blue: 255.0 / 255.0, alpha: 0.34),
                halo: NSColor(srgbRed: 1.0, green: 1.0, blue: 1.0, alpha: 1.0),
                shadowRim: NSColor(srgbRed: 25.0 / 255.0, green: 10.0 / 255.0, blue: 50.0 / 255.0, alpha: 0.36)
            )
        }
        // Exact light-mode Linger purple tokens from tab-overlay.ts:
        // #8A56D6 primary, #A57AF2 -> #7A45D0 gradient, rgba(138, 86, 214, 0.40) glow.
        return OverlayPalette(
            primary: NSColor(srgbRed: 138.0 / 255.0, green: 86.0 / 255.0, blue: 214.0 / 255.0, alpha: 1.0),
            gradientTop: NSColor(srgbRed: 165.0 / 255.0, green: 122.0 / 255.0, blue: 242.0 / 255.0, alpha: 1.0),
            gradientBottom: NSColor(srgbRed: 122.0 / 255.0, green: 69.0 / 255.0, blue: 208.0 / 255.0, alpha: 1.0),
            glow: NSColor(srgbRed: 138.0 / 255.0, green: 86.0 / 255.0, blue: 214.0 / 255.0, alpha: 0.40),
            halo: NSColor(srgbRed: 1.0, green: 1.0, blue: 1.0, alpha: 1.0),
            shadowRim: NSColor(srgbRed: 25.0 / 255.0, green: 10.0 / 255.0, blue: 50.0 / 255.0, alpha: 0.32)
        )
    }
}

private final class LingerWindowOverlayView: NSView {
    static let padding: CGFloat = 14.0
    private static let cornerRadius: CGFloat = 10.0
    private static let borderWidth: CGFloat = 2.5
    private static let badgeSize: CGFloat = 24.0

    override var isOpaque: Bool { false }

    override func draw(_ dirtyRect: NSRect) {
        super.draw(dirtyRect)
        NSColor.clear.setFill()
        dirtyRect.fill()

        let pad = Self.padding
        let targetRect = bounds.insetBy(dx: pad, dy: pad)
        guard targetRect.width >= 10, targetRect.height >= 10 else { return }

        let palette = OverlayPalette.forAppearance(effectiveAppearance)

        // 1. Linger purple glowing border matching macOS 10pt window corner radius.
        let borderRect = targetRect.insetBy(dx: 0.5, dy: 0.5)
        let borderPath = NSBezierPath(
            roundedRect: borderRect,
            xRadius: Self.cornerRadius,
            yRadius: Self.cornerRadius
        )
        borderPath.lineWidth = Self.borderWidth

        NSGraphicsContext.saveGraphicsState()
        let glowShadow = NSShadow()
        glowShadow.shadowColor = palette.glow
        glowShadow.shadowBlurRadius = 9.0
        glowShadow.shadowOffset = .zero
        glowShadow.set()
        palette.primary.setStroke()
        borderPath.stroke()
        NSGraphicsContext.restoreGraphicsState()

        palette.primary.setStroke()
        borderPath.stroke()

        // Delicate inner luminous rim for crisp legibility against dark or bright chrome.
        let innerRect = borderRect.insetBy(dx: 1.5, dy: 1.5)
        if innerRect.width > 8 && innerRect.height > 8 {
            let innerPath = NSBezierPath(
                roundedRect: innerRect,
                xRadius: max(2.0, Self.cornerRadius - 1.5),
                yRadius: max(2.0, Self.cornerRadius - 1.5)
            )
            innerPath.lineWidth = 0.75
            palette.halo.withAlphaComponent(0.24).setStroke()
            innerPath.stroke()
        }

        // 2. Circular 24x24pt Linger purple badge pinned to the top-left corner,
        //    offset slightly outward so window traffic lights stay unobstructed.
        let badgeRect = NSRect(
            x: targetRect.minX - 6.0,
            y: targetRect.maxY - Self.badgeSize + 6.0,
            width: Self.badgeSize,
            height: Self.badgeSize
        )
        drawControlBadge(in: badgeRect, palette: palette)
    }

    private func drawControlBadge(in rect: NSRect, palette: OverlayPalette) {
        let badgePath = NSBezierPath(ovalIn: rect)

        // Soft purple aura + dark-violet drop shadow behind the badge.
        NSGraphicsContext.saveGraphicsState()
        let aura = NSShadow()
        aura.shadowColor = palette.glow
        aura.shadowBlurRadius = 7.0
        aura.shadowOffset = .zero
        aura.set()
        palette.primary.setFill()
        badgePath.fill()
        NSGraphicsContext.restoreGraphicsState()

        NSGraphicsContext.saveGraphicsState()
        let drop = NSShadow()
        drop.shadowColor = palette.shadowRim
        drop.shadowBlurRadius = 4.0
        drop.shadowOffset = NSSize(width: 0.0, height: -1.0)
        drop.set()
        palette.gradientBottom.setFill()
        badgePath.fill()
        NSGraphicsContext.restoreGraphicsState()

        // Diagonal Linger purple gradient (#A57AF2 -> #7A45D0 light, #D2B4FF -> #A677F6 dark).
        NSGraphicsContext.saveGraphicsState()
        badgePath.addClip()
        if let gradient = NSGradient(starting: palette.gradientTop, ending: palette.gradientBottom) {
            gradient.draw(in: rect, angle: -45.0)
        }
        NSGraphicsContext.restoreGraphicsState()

        // Crisp 1.5pt pure white outer rim.
        let rimPath = NSBezierPath(ovalIn: rect.insetBy(dx: 0.75, dy: 0.75))
        rimPath.lineWidth = 1.5
        palette.halo.setStroke()
        rimPath.stroke()

        // Clean white screen-and-agent icon silhouette inside the badge.
        drawScreenAgentGlyph(in: rect, color: palette.halo)
    }

    private func drawScreenAgentGlyph(in badgeRect: NSRect, color: NSColor) {
        let cx = badgeRect.midX
        let cy = badgeRect.midY

        // Mini monitor frame centered slightly above the vertical midpoint.
        let screenRect = NSRect(x: cx - 5.5, y: cy - 2.6, width: 11.0, height: 7.4)
        let screenPath = NSBezierPath(roundedRect: screenRect, xRadius: 1.6, yRadius: 1.6)
        screenPath.lineWidth = 1.35
        color.setStroke()
        screenPath.stroke()

        // Monitor stand neck and base bar.
        let stand = NSBezierPath()
        stand.lineWidth = 1.3
        stand.lineCapStyle = .round
        stand.move(to: NSPoint(x: cx, y: screenRect.minY - 0.3))
        stand.line(to: NSPoint(x: cx, y: screenRect.minY - 2.1))
        stand.move(to: NSPoint(x: cx - 2.6, y: screenRect.minY - 2.2))
        stand.line(to: NSPoint(x: cx + 2.6, y: screenRect.minY - 2.2))
        stand.stroke()

        // Mini sculpted cursor / agent spark silhouette inside the screen.
        let cursor = NSBezierPath()
        cursor.move(to: NSPoint(x: cx - 1.9, y: screenRect.maxY - 1.6))
        cursor.line(to: NSPoint(x: cx + 2.2, y: screenRect.midY + 0.1))
        cursor.line(to: NSPoint(x: cx + 0.1, y: screenRect.midY - 0.4))
        cursor.line(to: NSPoint(x: cx - 0.7, y: screenRect.minY + 1.5))
        cursor.close()
        color.setFill()
        cursor.fill()
    }
}

private struct TrackedWindowGeometry {
    let appKitFrame: NSRect
    let layer: Int
}

private func queryWindowGeometry(windowID: UInt32) -> TrackedWindowGeometry? {
    guard let list = CGWindowListCopyWindowInfo([.optionIncludingWindow], CGWindowID(windowID)) as? [[String: Any]],
          let info = list.first else {
        return nil
    }
    let isOnScreen = (info[kCGWindowIsOnscreen as String] as? Bool) ?? false
    if !isOnScreen {
        return nil
    }
    let alpha = (info[kCGWindowAlpha as String] as? Double) ?? 1.0
    if alpha <= 0.01 {
        return nil
    }
    guard let boundsDict = info[kCGWindowBounds as String] as? NSDictionary,
          let cgRect = CGRect(dictionaryRepresentation: boundsDict),
          cgRect.width >= 10.0,
          cgRect.height >= 10.0 else {
        return nil
    }
    // Quartz bounds use a top-left origin on the primary display; AppKit uses bottom-left.
    let primaryHeight = CGDisplayBounds(CGMainDisplayID()).height
    let appKitY = primaryHeight - cgRect.origin.y - cgRect.size.height
    let frame = NSRect(
        x: cgRect.origin.x,
        y: appKitY,
        width: cgRect.size.width,
        height: cgRect.size.height
    )
    let layer = (info[kCGWindowLayer as String] as? Int) ?? 0
    return TrackedWindowGeometry(appKitFrame: frame, layer: layer)
}

@MainActor
private final class LingerWindowOverlay {
    private let windowID: UInt32
    private let window: NSWindow
    private let overlayView: LingerWindowOverlayView
    private var timer: Timer?
    private var lastFrame: NSRect = .zero
    private var closed = false

    init(windowID: UInt32) {
        self.windowID = windowID
        self.overlayView = LingerWindowOverlayView(frame: .zero)
        let overlayWindow = NSWindow(
            contentRect: .zero,
            styleMask: .borderless,
            backing: .buffered,
            defer: false
        )
        overlayWindow.ignoresMouseEvents = true
        overlayWindow.backgroundColor = .clear
        overlayWindow.isOpaque = false
        overlayWindow.hasShadow = false
        overlayWindow.isReleasedWhenClosed = false
        overlayWindow.sharingType = .none
        overlayWindow.collectionBehavior = [.canJoinAllSpaces, .transient, .ignoresCycle]
        overlayWindow.level = .normal
        overlayWindow.contentView = overlayView
        self.window = overlayWindow

        syncFrame()
        let scheduled = Timer(timeInterval: overlayTrackInterval, repeats: true) { [weak self] _ in
            Task { @MainActor [weak self] in
                self?.syncFrame()
            }
        }
        RunLoop.main.add(scheduled, forMode: .common)
        self.timer = scheduled
    }

    private func syncFrame() {
        guard !closed else { return }
        guard let geometry = queryWindowGeometry(windowID: windowID) else {
            if window.isVisible {
                window.orderOut(nil)
            }
            return
        }
        let pad = LingerWindowOverlayView.padding
        let paddedFrame = geometry.appKitFrame.insetBy(dx: -pad, dy: -pad)
        if !lastFrame.equalTo(paddedFrame) {
            lastFrame = paddedFrame
            window.setFrame(paddedFrame, display: true)
            overlayView.frame = NSRect(origin: .zero, size: paddedFrame.size)
            overlayView.needsDisplay = true
        }
        let targetLevel: NSWindow.Level = geometry.layer == 0
            ? .normal
            : NSWindow.Level(rawValue: geometry.layer)
        if window.level != targetLevel {
            window.level = targetLevel
        }
        window.order(.above, relativeTo: Int(windowID))
    }

    func close() {
        guard !closed else { return }
        closed = true
        timer?.invalidate()
        timer = nil
        window.orderOut(nil)
        window.close()
    }
}

@available(macOS 14.0, *)
private final class WindowStreamDelegate: NSObject, SCStreamDelegate, SCStreamOutput {
    let windowID: UInt32
    let token: UUID
    let onStopped: (UInt32, UUID, Bool) -> Void

    init(windowID: UInt32, token: UUID, onStopped: @escaping (UInt32, UUID, Bool) -> Void) {
        self.windowID = windowID
        self.token = token
        self.onStopped = onStopped
    }

    func stream(_ stream: SCStream, didStopWithError error: Error) {
        let nsError = error as NSError
        let stoppedByUser = nsError.code == userStoppedCode
        onStopped(windowID, token, stoppedByUser)
    }

    func stream(
        _ stream: SCStream,
        didOutputSampleBuffer sampleBuffer: CMSampleBuffer,
        of type: SCStreamOutputType
    ) {
        // No-op consumer prevents ScreenCaptureKit dropped-frame warnings while
        // keeping the per-window preview and sharing indicator alive.
    }
}

@available(macOS 14.0, *)
private struct ActiveWindow {
    let windowID: UInt32
    let token: UUID
    var pid: Int
    var appName: String
    var bundleID: String
    var stream: SCStream?
    var delegate: WindowStreamDelegate?
    var overlay: LingerWindowOverlay?
}

@available(macOS 14.0, *)
private func makeStreamConfiguration(for window: SCWindow) -> SCStreamConfiguration {
    let config = SCStreamConfiguration()
    config.pixelFormat = kCVPixelFormatType_32BGRA
    config.showsCursor = false
    config.shouldBeOpaque = false
    config.ignoreShadowsSingleWindow = true
    config.queueDepth = 5
    config.minimumFrameInterval = CMTime(value: 1, timescale: 15)

    // Scale proportionally to the window's frame clamped to max 1280px,
    // minimum 320x200, and even pixel dimensions for crisp previews.
    let backingScale: CGFloat = 2.0
    let rawWidth = max(window.frame.width, 1.0) * backingScale
    let rawHeight = max(window.frame.height, 1.0) * backingScale
    let maxSide = max(rawWidth, rawHeight)
    let ratio = maxSide > 1280.0 ? (1280.0 / maxSide) : 1.0
    let clampedWidth = max(320, min(1280, Int((rawWidth * ratio).rounded())))
    let clampedHeight = max(200, min(1280, Int((rawHeight * ratio).rounded())))
    config.width = (clampedWidth / 2) * 2
    config.height = (clampedHeight / 2) * 2
    return config
}

@available(macOS 14.0, *)
private final class WindowShareManager: @unchecked Sendable {
    private let queue = DispatchQueue(label: "com.heylinger.window-share")
    private let sampleQueue = DispatchQueue(label: "com.heylinger.window-share.samples", qos: .utility)
    private var streamsByWindowID: [UInt32: ActiveWindow] = [:]

    func watch(windowID: UInt32, pid: Int, appName: String, bundleID: String) {
        guard windowID != 0 else { return }
        queue.async { [weak self] in
            guard let self else { return }
            if var existing = self.streamsByWindowID[windowID] {
                if pid > 0 { existing.pid = pid }
                if !appName.isEmpty { existing.appName = appName }
                if !bundleID.isEmpty { existing.bundleID = bundleID }
                self.streamsByWindowID[windowID] = existing
                return
            }

            let token = UUID()
            let entry = ActiveWindow(
                windowID: windowID,
                token: token,
                pid: pid,
                appName: appName,
                bundleID: bundleID,
                stream: nil,
                delegate: nil,
                overlay: nil
            )
            self.streamsByWindowID[windowID] = entry

            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                let overlay = LingerWindowOverlay(windowID: windowID)
                self.queue.async { [weak self] in
                    guard let self,
                          var current = self.streamsByWindowID[windowID],
                          current.token == token else {
                        DispatchQueue.main.async { overlay.close() }
                        return
                    }
                    current.overlay = overlay
                    self.streamsByWindowID[windowID] = current
                }
            }

            Task { [weak self] in
                guard let self else { return }
                do {
                    let content = try await SCShareableContent.excludingDesktopWindows(
                        false,
                        onScreenWindowsOnly: false
                    )
                    guard let window = content.windows.first(where: { $0.windowID == windowID }) else {
                        self.clearIfMatching(windowID: windowID, token: token)
                        return
                    }
                    let filter = SCContentFilter(desktopIndependentWindow: window)
                    let config = makeStreamConfiguration(for: window)
                    let delegate = WindowStreamDelegate(windowID: windowID, token: token) { [weak self] id, tok, byUser in
                        self?.handleStopped(windowID: id, token: tok, byUser: byUser)
                    }
                    let stream = SCStream(filter: filter, configuration: config, delegate: delegate)
                    try stream.addStreamOutput(delegate, type: .screen, sampleHandlerQueue: self.sampleQueue)

                    let shouldStart: Bool = self.queue.sync {
                        guard var current = self.streamsByWindowID[windowID], current.token == token else {
                            return false
                        }
                        if current.pid == 0, let owningApp = window.owningApplication {
                            current.pid = Int(owningApp.processID)
                        }
                        if current.bundleID.isEmpty, let owningApp = window.owningApplication {
                            current.bundleID = owningApp.bundleIdentifier
                        }
                        if current.appName.isEmpty, let owningApp = window.owningApplication {
                            current.appName = owningApp.applicationName
                        }
                        current.stream = stream
                        current.delegate = delegate
                        self.streamsByWindowID[windowID] = current
                        return true
                    }
                    guard shouldStart else {
                        return
                    }
                    try await stream.startCapture()
                } catch {
                    self.clearIfMatching(windowID: windowID, token: token)
                }
            }
        }
    }

    func stop(windowID: UInt32) {
        guard windowID != 0 else { return }
        queue.async { [weak self] in
            guard let self, let removed = self.streamsByWindowID.removeValue(forKey: windowID) else {
                return
            }
            self.teardown(entries: [removed], wait: false)
        }
    }

    func stopApp(pid: Int, bundleID: String) {
        let normalizedBundle = bundleID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard pid > 0 || !normalizedBundle.isEmpty else { return }
        queue.async { [weak self] in
            guard let self else { return }
            var removed: [ActiveWindow] = []
            for (id, entry) in self.streamsByWindowID {
                let pidMatches = pid > 0 && entry.pid == pid
                let bundleMatches = !normalizedBundle.isEmpty && entry.bundleID.lowercased() == normalizedBundle
                if pidMatches || bundleMatches {
                    removed.append(entry)
                    self.streamsByWindowID.removeValue(forKey: id)
                }
            }
            if !removed.isEmpty {
                self.teardown(entries: removed, wait: false)
            }
        }
    }

    func stopAll(wait: Bool) {
        let removed: [ActiveWindow] = queue.sync {
            let entries = Array(streamsByWindowID.values)
            streamsByWindowID.removeAll()
            return entries
        }
        guard !removed.isEmpty else { return }
        teardown(entries: removed, wait: wait)
    }

    private func teardown(entries: [ActiveWindow], wait: Bool) {
        let overlays = entries.compactMap(\.overlay)
        if !overlays.isEmpty {
            DispatchQueue.main.async {
                for overlay in overlays {
                    overlay.close()
                }
            }
        }
        let streams = entries.compactMap(\.stream)
        guard !streams.isEmpty else { return }
        if wait {
            let group = DispatchGroup()
            for stream in streams {
                group.enter()
                Task {
                    try? await stream.stopCapture()
                    group.leave()
                }
            }
            _ = group.wait(timeout: .now() + .seconds(2))
        } else {
            for stream in streams {
                Task {
                    try? await stream.stopCapture()
                }
            }
        }
    }

    private func clearIfMatching(windowID: UInt32, token: UUID) {
        queue.async { [weak self] in
            guard let self,
                  let current = self.streamsByWindowID[windowID],
                  current.token == token else {
                return
            }
            self.streamsByWindowID.removeValue(forKey: windowID)
            if let overlay = current.overlay {
                DispatchQueue.main.async { overlay.close() }
            }
        }
    }

    private func handleStopped(windowID: UInt32, token: UUID, byUser: Bool) {
        queue.async { [weak self] in
            guard let self else { return }
            var pid = 0
            var bundleID = ""
            if let current = self.streamsByWindowID[windowID], current.token == token {
                pid = current.pid
                bundleID = current.bundleID
                self.streamsByWindowID.removeValue(forKey: windowID)
                if let overlay = current.overlay {
                    DispatchQueue.main.async { overlay.close() }
                }
            }
            if byUser {
                emitJSON([
                    "stopped_by_user": windowID,
                    "pid": pid,
                    "bundle_id": bundleID,
                ])
            }
        }
    }
}

if #available(macOS 14.0, *) {
    // Initialize the CoreGraphics / AppKit WindowServer connection on the main
    // thread before ScreenCaptureKit touches CGS (prevents CGS_REQUIRE_INIT
    // SIGABRT) while keeping the helper hidden from the Dock and Cmd+Tab.
    _ = CGMainDisplayID()
    let app = NSApplication.shared
    app.setActivationPolicy(.accessory)

    let manager = WindowShareManager()
    DispatchQueue.global(qos: .userInitiated).async {
        while let line = readLine(strippingNewline: true) {
            guard let data = line.data(using: .utf8),
                  let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
                continue
            }
            if let raw = object["watch"] as? NSNumber {
                let pid = (object["pid"] as? NSNumber)?.intValue ?? 0
                let appName = (object["app_name"] as? String) ?? ""
                let bundleID = (object["bundle_id"] as? String) ?? ""
                manager.watch(
                    windowID: raw.uint32Value,
                    pid: pid,
                    appName: appName,
                    bundleID: bundleID
                )
            } else if let raw = object["stop"] as? NSNumber {
                manager.stop(windowID: raw.uint32Value)
            } else if let stopApp = object["stop_app"] as? [String: Any] {
                let pid = (stopApp["pid"] as? NSNumber)?.intValue ?? 0
                let bundleID = (stopApp["bundle_id"] as? String) ?? ""
                manager.stopApp(pid: pid, bundleID: bundleID)
            } else if (object["stop_all"] as? Bool) == true {
                manager.stopAll(wait: false)
            }
        }
        manager.stopAll(wait: true)
        DispatchQueue.main.async {
            app.terminate(nil)
        }
    }
    app.run()
} else {
    exit(0)
}
