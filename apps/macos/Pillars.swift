// Pillars for Mac: a window and a menu bar item around `among-node panel --app`.
// It has no network code of its own. Everything it shows comes from that program,
// which ends when this app does.
import AppKit
import ServiceManagement
import WebKit

let chinese = Locale.preferredLanguages.first?.hasPrefix("zh") ?? false
func t(_ zh: String, _ en: String) -> String { chinese ? zh : en }

/// The bundled among-node. Each request is one line, and so is each answer.
final class Program {
    private let process = Process(), input = Pipe(), output = Pipe()
    private var buffer = Data(), waiting: [([String: Any]) -> Void] = []
    var ended: (() -> Void)?

    func start() throws {
        process.executableURL = Bundle.main.url(forAuxiliaryExecutable: "among-node")
        process.arguments = ["panel", "--app"]
        process.standardInput = input
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        output.fileHandleForReading.readabilityHandler = { [weak self] handle in
            let data = handle.availableData
            if data.isEmpty { handle.readabilityHandler = nil }
            DispatchQueue.main.async { self?.receive(data) }
        }
        process.terminationHandler = { [weak self] _ in DispatchQueue.main.async { self?.ended?() } }
        try process.run()
    }

    func ask(_ request: String, _ answer: @escaping ([String: Any]) -> Void) {
        guard process.isRunning else { return }
        waiting.append(answer)
        try? input.fileHandleForWriting.write(contentsOf: Data((request + "\n").utf8))
    }

    private func receive(_ data: Data) {
        buffer.append(data)
        while let end = buffer.firstIndex(of: 10) {
            let line = buffer[buffer.startIndex..<end]
            let value = (try? JSONSerialization.jsonObject(with: line)) as? [String: Any]
            buffer.removeSubrange(buffer.startIndex...end)
            if !waiting.isEmpty { waiting.removeFirst()(value ?? [:]) }
        }
    }

    /// Closing the pipe asks the program to say goodbye to the network and end.
    func stop() {
        ended = nil
        guard process.isRunning else { return }
        try? input.fileHandleForWriting.close()
        let deadline = Date().addingTimeInterval(5)
        while process.isRunning && Date() < deadline { usleep(20_000) }
        if process.isRunning { process.terminate() }
    }
}

final class App: NSObject, NSApplicationDelegate, NSWindowDelegate, NSMenuDelegate, WKNavigationDelegate {
    private var program = Program(), signedIn = Date.distantPast, timer: Timer?
    private var item: NSStatusItem!, window: NSWindow!, page: WKWebView!
    private let state = NSMenuItem(title: "", action: nil, keyEquivalent: "")
    private let login = NSMenuItem(title: t("登录时打开", "Open at login"), action: #selector(toggleLogin), keyEquivalent: "")
    private let checkFolder = ProcessInfo.processInfo.environment["PILLARS_CHECK"]

    func applicationDidFinishLaunching(_ notification: Notification) {
        signal(SIGPIPE, SIG_IGN) // a program that has ended is reported by `ended`
        makeMenus()
        makeWindow()
        launch()
        timer = Timer.scheduledTimer(withTimeInterval: 3, repeats: true) { [weak self] _ in self?.refresh() }
        if let checkFolder { check(checkFolder) }
    }

    private func launch() {
        program = Program()
        program.ended = { [weak self] in self?.programEnded() }
        do { try program.start() } catch { return programEnded() }
        showWindow()
        refresh()
    }

    private func programEnded() {
        show(symbol: "exclamationmark.triangle", text: t("已停止，没有分享任何东西", "Stopped. Nothing is shared"))
        if checkFolder != nil { print("the program ended"); exit(1) }
        let alert = NSAlert()
        alert.messageText = t("分享程序意外停止了", "The sharing program stopped unexpectedly")
        alert.informativeText = t("现在没有分享任何东西。", "Nothing is shared now.")
        alert.addButton(withTitle: t("重新启动", "Start again"))
        alert.addButton(withTitle: t("退出", "Quit"))
        NSApp.activate(ignoringOtherApps: true)
        if alert.runModal() == .alertFirstButtonReturn { signedIn = .distantPast; launch() } else { NSApp.terminate(nil) }
    }

    // MARK: Window

    private func makeWindow() {
        let settings = WKWebViewConfiguration()
        settings.websiteDataStore = .nonPersistent()
        page = WKWebView(frame: .zero, configuration: settings)
        page.navigationDelegate = self
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 860, height: 640),
                          styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        window.title = "Pillars"
        window.contentView = page
        window.contentMinSize = NSSize(width: 420, height: 420)
        window.isReleasedWhenClosed = false
        window.delegate = self
        window.center()
        if checkFolder == nil { window.setFrameAutosaveName("panel") }
    }

    @objc private func showWindow() {
        // A sign-in lasts 12 hours. Renewing it only when needed keeps half-typed text.
        if Date().timeIntervalSince(signedIn) > 11 * 3600 {
            program.ask("link") { [weak self] answer in
                guard let self, let link = answer["link"] as? String, let url = URL(string: link) else { return }
                self.signedIn = Date()
                // The secret is after "#", and a change there alone would not load the page again.
                var address = URLComponents(url: url, resolvingAgainstBaseURL: false)!
                address.query = "at=\(Int(Date().timeIntervalSince1970))"
                self.page.load(URLRequest(url: address.url!))
            }
        }
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func windowDidBecomeKey(_ notification: Notification) {
        if signedIn != .distantPast && Date().timeIntervalSince(signedIn) > 11 * 3600 { showWindow() }
    }

    /// The window only ever shows this computer's own page.
    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        let url = action.request.url
        if url?.host == "localhost" || url?.scheme == "about" { return decisionHandler(.allow) }
        decisionHandler(.cancel)
        if let url, action.navigationType == .linkActivated, url.scheme == "https" { NSWorkspace.shared.open(url) }
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool { showWindow(); return false }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }
    func applicationWillTerminate(_ notification: Notification) { program.stop() }

    // MARK: Menus

    private func makeMenus() {
        let menu = NSMenu()
        menu.delegate = self
        menu.addItem(state)
        menu.addItem(.separator())
        menu.addItem(withTitle: t("打开 Pillars", "Open Pillars"), action: #selector(showWindow), keyEquivalent: "").target = self
        login.target = self
        menu.addItem(login)
        menu.addItem(.separator())
        menu.addItem(withTitle: t("停止分享并退出", "Stop sharing and quit"), action: #selector(NSApplication.terminate(_:)), keyEquivalent: "")
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        item.menu = menu
        show(symbol: "link", text: t("正在启动…", "Starting…"))

        // Copy and paste reach the page only through an Edit menu.
        let bar = NSMenu(), app = NSMenu(), edit = NSMenu(title: t("编辑", "Edit")), windows = NSMenu(title: t("窗口", "Window"))
        app.addItem(withTitle: t("停止分享并退出", "Stop sharing and quit"), action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        edit.addItem(withTitle: t("撤销", "Undo"), action: Selector(("undo:")), keyEquivalent: "z")
        edit.addItem(withTitle: t("剪切", "Cut"), action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        edit.addItem(withTitle: t("拷贝", "Copy"), action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.addItem(withTitle: t("粘贴", "Paste"), action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        edit.addItem(withTitle: t("全选", "Select All"), action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        windows.addItem(withTitle: t("关闭窗口", "Close Window"), action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        for menu in [app, edit, windows] {
            let entry = NSMenuItem(title: menu.title, action: nil, keyEquivalent: "")
            entry.submenu = menu
            bar.addItem(entry)
        }
        NSApp.mainMenu = bar
    }

    func menuWillOpen(_ menu: NSMenu) { login.state = SMAppService.mainApp.status == .enabled ? .on : .off; refresh() }

    @objc private func toggleLogin() {
        do {
            if SMAppService.mainApp.status == .enabled { try SMAppService.mainApp.unregister() } else { try SMAppService.mainApp.register() }
        } catch { NSAlert(error: error).runModal() }
    }

    private func show(symbol: String, text: String) {
        state.title = text
        let image = NSImage(systemSymbolName: symbol, accessibilityDescription: text)
        image?.isTemplate = true
        item.button?.image = image
        item.button?.toolTip = "Pillars: " + text
    }

    private func refresh() {
        program.ask("status") { [weak self] answer in
            guard let view = answer["status"] as? [String: Any] else { return }
            let status = view["status"] as? [String: Any] ?? [:], shares = view["shares"] as? [Any] ?? []
            let watching = (status["shares"] as? [[String: Any]] ?? []).flatMap { $0["people"] as? [[String: Any]] ?? [] }
                .filter { $0["watching"] as? Bool == true }.count
            switch (view["joined"] as? Bool ?? false, status["state"] as? String) {
            case (false, _): self?.show(symbol: "link", text: t("还没有接入网络", "Not joined yet"))
            case (_, "connected") where watching > 0:
                self?.show(symbol: "eye.fill", text: t("\(watching) 人正在看", "\(watching) viewing now"))
            case (_, "connected") where shares.isEmpty:
                self?.show(symbol: "link", text: t("已连接，没有分享任何东西", "Connected. Nothing is shared"))
            case (_, "connected"):
                self?.show(symbol: "link.circle.fill", text: t("已连接，\(shares.count) 个分享", "Connected. Shares: \(shares.count)"))
            case (_, "connecting"): self?.show(symbol: "ellipsis.circle", text: t("正在连接…", "Connecting…"))
            case (_, "removed"): self?.show(symbol: "exclamationmark.triangle", text: t("管理员移除了这台电脑", "Removed by the operator"))
            default: self?.show(symbol: "pause.circle", text: t("已断开，没有分享任何东西", "Disconnected. Nothing is shared"))
            }
        }
    }

    // MARK: Check

    /// With PILLARS_CHECK=FOLDER the app saves a picture of its page, says what it shows and ends.
    private func check(_ folder: String, tries: Int = 60) {
        page.evaluateJavaScript("document.querySelector('form textarea') ? document.querySelector('h1').textContent : ''") { [self] value, _ in
            guard let title = value as? String, !title.isEmpty else {
                if tries == 0 { print("the page did not open"); exit(1) }
                return DispatchQueue.main.asyncAfter(deadline: .now() + 0.25) { self.check(folder, tries: tries - 1) }
            }
            page.takeSnapshot(with: nil) { [self] image, _ in
                guard let tiff = image?.tiffRepresentation, let png = NSBitmapImageRep(data: tiff)?.representation(using: .png, properties: [:]),
                      (try? png.write(to: URL(fileURLWithPath: folder).appendingPathComponent("panel.png"))) != nil else { print("no picture"); exit(1) }
                print("page: \(title)")
                print("menu: \(state.title)")
                fflush(stdout)
                NSApp.terminate(nil)
            }
        }
    }
}

let application = NSApplication.shared
let delegate = App()
application.delegate = delegate
application.setActivationPolicy(.regular)
application.run()
