// Pillars for Mac: a menu bar item around `among-node app`. It has no window, no
// Dock icon and no network code of its own. Everything it shows comes from that
// program, which ends when this app does.
import AppKit
import ServiceManagement

let chinese = Locale.preferredLanguages.first?.hasPrefix("zh") ?? false
func t(_ zh: String, _ en: String) -> String { chinese ? zh : en }

struct Answer: Decodable {
    struct State: Decodable {
        struct Share: Decodable { let name, target: String }
        struct Person: Decodable { let name: String; let watching: Bool }
        struct Public: Decodable { let address, until: String; let watching: Bool }
        struct ShareStatus: Decodable {
            let name, state: String, expiresAt: String?, access: String?, people: [Person]?
            let `public`: Public? // set while anyone can open it
        }
        struct Status: Decodable { let state: String; let shares: [ShareStatus]?; let mayPublish, mayLook: Bool? }
        let joined: Bool, node: String?, account: String?, signingIn: Bool?, shares: [Share], status: Status, down: [String]?, failure: String?
    }
    struct Service: Decodable { let port: Int, program: String, sensitive: String?, app: Bool? }
    struct Network: Decodable {
        struct Item: Decodable { let name, state: String, detail: String?, millis: Int?, ready: Int?, total: Int? }
        struct Part: Decodable { let state: String, items: [Item]?, more: Int? }
        let at: String, paths, trust, edges: Part
    }
    var state: State?, services: [Service]?, link, page: String?, network: Network?, error: String?
}

/// The Pillars logo as lines for the menu bar: a ring around three pillars. The
/// ring tells how the connection is, and a star lights up while someone is viewing.
enum Mark: String, CaseIterable {
    case connected, watching, connecting, off, new, problem

    func image(_ title: String, side: CGFloat = 18) -> NSImage {
        let image = NSImage(size: NSSize(width: side, height: side), flipped: true) { _ in
            NSGraphicsContext.current?.cgContext.scaleBy(x: side / 18, y: side / 18)
            draw()
            return true
        }
        image.isTemplate = true // macOS colors it for light and dark menu bars
        image.accessibilityDescription = title
        return image
    }

    private func draw() {
        NSColor.black.withAlphaComponent(self == .off ? 0.5 : 1).set()
        line(1.7, [(5.9, 12.7), (5.9, 7.5), (7.4, 5.3)])
        line(1.7, [(9.2, 12.7), (9.2, 8.2)])
        line(1.7, [(12.3, 12.7), (12.3, 10.2)])
        let ring = NSBezierPath()
        ring.lineWidth = 1.35
        ring.lineCapStyle = .round
        switch self {
        case .watching, .new, .problem: // open where the sign goes
            ring.appendArc(withCenter: NSPoint(x: 9, y: 9), radius: 7.4, startAngle: -7, endAngle: -77.5)
        default:
            ring.appendOval(in: NSRect(x: 1.6, y: 1.6, width: 14.8, height: 14.8))
        }
        if self == .connecting { ring.setLineDash([1.9, 2.75], count: 2, phase: 0) }
        ring.stroke()
        switch self {
        case .watching:
            let star = NSBezierPath()
            for point in 0..<8 {
                let angle = CGFloat(point) * .pi / 4, reach: CGFloat = point.isMultiple(of: 2) ? 3.5 : 1.19
                let place = NSPoint(x: 14.3 + reach * sin(angle), y: 3.8 - reach * cos(angle))
                point == 0 ? star.move(to: place) : star.line(to: place)
            }
            star.close()
            star.fill()
        case .new:
            line(1.5, [(14.3, 1.6), (14.3, 5.6)])
            line(1.5, [(12.3, 3.6), (16.3, 3.6)])
        case .problem:
            line(1.7, [(14.3, 1.3), (14.3, 3.9)])
            line(1.7, [(14.3, 6.3), (14.3, 6.32)])
        default: break
        }
    }

    private func line(_ width: CGFloat, _ points: [(CGFloat, CGFloat)]) {
        let path = NSBezierPath()
        path.lineWidth = width
        path.lineCapStyle = .round
        path.lineJoinStyle = .round
        path.move(to: NSPoint(x: points[0].0, y: points[0].1))
        points.dropFirst().forEach { path.line(to: NSPoint(x: $0.0, y: $0.1)) }
        path.stroke()
    }
}

/// The bundled among-node. Each request is one line of JSON, and so is each answer.
final class Program {
    private let process = Process(), input = Pipe(), output = Pipe()
    private var buffer = Data(), waiting: [(Answer) -> Void] = []
    var ended: (() -> Void)?

    func start() throws {
        process.executableURL = Bundle.main.url(forAuxiliaryExecutable: "among-node")
        process.arguments = ["app"]
        process.standardInput = input
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        output.fileHandleForReading.readabilityHandler = { [weak self] handle in
            let data = handle.availableData
            if data.isEmpty { handle.readabilityHandler = nil }
            RunLoop.main.perform(inModes: [.common]) { self?.receive(data) } // also while the menu is open
        }
        process.terminationHandler = { [weak self] _ in DispatchQueue.main.async { self?.ended?() } }
        try process.run()
    }

    func ask(_ request: [String: Any], _ answer: @escaping (Answer) -> Void) {
        guard process.isRunning, var line = try? JSONSerialization.data(withJSONObject: request) else { return }
        line.append(10)
        waiting.append(answer)
        try? input.fileHandleForWriting.write(contentsOf: line)
    }

    var busy: Bool { !waiting.isEmpty }

    private func receive(_ data: Data) {
        buffer.append(data)
        while let end = buffer.firstIndex(of: 10) {
            let value = try? JSONDecoder().decode(Answer.self, from: buffer[buffer.startIndex..<end])
            buffer.removeSubrange(buffer.startIndex...end)
            if !waiting.isEmpty { waiting.removeFirst()(value ?? Answer(error: "unreadable answer")) }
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

/// A menu item that runs a closure.
final class Item: NSMenuItem {
    private var run: (() -> Void)?
    convenience init(_ title: String, key: String = "", _ run: (() -> Void)? = nil) {
        self.init(title: title, action: run == nil ? nil : #selector(act), keyEquivalent: key)
        self.run = run
        target = self
        isEnabled = run != nil
    }
    convenience init(_ title: String, items: [NSMenuItem]) {
        self.init(title: title, action: nil, keyEquivalent: "")
        let menu = NSMenu()
        menu.autoenablesItems = false
        items.forEach(menu.addItem)
        submenu = menu
    }
    @objc private func act() { run?() }
}

final class App: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private var program = Program(), timer: Timer?, item: NSStatusItem!
    private let menu = NSMenu()
    private var state: Answer.State?, services: [Answer.Service] = [], working: String?, problem: String?, stopped = false, note: String?
    private var network: Answer.Network?
    private let checking = ProcessInfo.processInfo.environment["PILLARS_CHECK"] != nil

    func applicationDidFinishLaunching(_ notification: Notification) {
        signal(SIGPIPE, SIG_IGN) // a program that has ended is reported by `ended`
        menu.delegate = self
        menu.autoenablesItems = false
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        item.menu = menu
        launch()
        let timer = Timer(timeInterval: 3, repeats: true) { [weak self] _ in self?.refresh() }
        RunLoop.main.add(timer, forMode: .common)
        self.timer = timer
    }

    private func launch() {
        stopped = false
        program = Program()
        program.ended = { [weak self] in self?.programEnded() }
        do { try program.start() } catch { return programEnded() }
        draw()
        refresh { [weak self] in
            guard let self else { return }
            if self.checking { return self.check() }
            // Nothing else tells a new owner where the app is.
            if self.state?.joined == false { self.item.button?.performClick(nil) }
        }
    }

    private func programEnded() {
        if checking { print("the program ended"); exit(1) }
        (stopped, state, working) = (true, nil, nil)
        draw()
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool { item.button?.performClick(nil); return false }
    func applicationWillTerminate(_ notification: Notification) { program.stop() }

    // MARK: Asking the program

    private func refresh(_ done: (() -> Void)? = nil) {
        guard done != nil || !program.busy else { return }
        program.ask(["do": "services"]) { [weak self] answer in
            guard let self else { return }
            if let state = answer.state { self.state = state }
            self.services = answer.services ?? []
            self.draw()
            done?()
        }
    }

    private func act(_ request: [String: Any], _ title: String) {
        (working, problem, note) = (title, nil, nil)
        draw()
        program.ask(request) { [weak self] answer in
            guard let self else { return }
            if let state = answer.state { self.state = state }
            (self.working, self.problem) = (nil, answer.error.map(self.explain))
            if let network = answer.network {
                self.network = network
                self.note = t("读好了，在“云端网络”里", "Done. See Cloud network")
            }
            if let page = answer.page.flatMap(URL.init(string:)), page.scheme == "https", !NSWorkspace.shared.open(page) {
                self.problem = t("打不开浏览器", "Cannot open the browser")
            }
            if let link = answer.link {
                NSPasteboard.general.clearContents()
                NSPasteboard.general.setString(link, forType: .string)
                self.note = request["do"] as? String == "publish" ? t("公开地址已复制，任何人都能打开", "The public address is copied. Anyone can open it")
                    : t("链接已复制，发给一个人即可", "The link is copied. Send it to one person")
            }
            self.draw()
            if self.problem != nil || self.note != nil { self.item.button?.performClick(nil) } // show how it went
        }
    }

    private func explain(_ error: String) -> String {
        let known: [(String, String, String)] = [
            ("invitation is invalid, expired", "邀请码无效、已过期或已被使用，请要一个新的", "The invitation is invalid, expired or already used. Ask for a new one"),
            ("not an invitation code", "刚复制的内容不是邀请码", "What you copied is not an invitation code"),
            ("incomplete or damaged", "邀请码不完整，请重新复制整段", "The invitation code is incomplete. Copy all of it"),
            ("missing required", "邀请码不完整，请重新复制整段", "The invitation code is incomplete. Copy all of it"),
            ("as many computers", "这个账户能接入的电脑已经满了，请先在其中一台上永久退出", "This account has as many computers as it may connect. Leave the network on one of them first"),
            ("may not connect", "这个账户不能接入电脑", "This account may not connect computers"),
            ("no more computers", "现在接入的电脑太多，请稍后再试", "Too many computers are connected. Try again later"),
            ("not verified", "这个账户的邮箱还没有验证，验证后再登录", "The email address of this account is not verified. Verify it, then sign in again"),
            ("sign-in", "登录没有完成，请再试一次", "The sign-in did not finish. Try again"),
            ("may not open pages", "这台电脑还不能公开网页，请联系网络管理员", "This computer may not open pages to everyone. Ask the network operator"),
            ("people can have a link", "这个服务的链接已经发满，请先收回所有链接", "This service has as many links as it may have. Take them back first"),
            ("not a web page", "这不是网页，不能用链接打开", "This is not a web page, so a link cannot open it"),
            ("not shared, or", "还没有连上网络，请稍等几秒再试", "Not connected yet. Try again in a few seconds"),
            ("may not see the state", "网络管理员还没有允许这台电脑查看", "The network's operator has not allowed this computer to look"),
            ("no current state", "云端暂时没有最新状态，请过几分钟再试", "The network has no current state. Try again in a few minutes"),
            ("cannot reach the network", "连不上网络，请检查网络后重试", "Cannot reach the network. Check your connection"),
            ("--allow-lan", "这是另一台设备的地址，菜单里只能分享本机服务", "That is another device. The menu shares this Mac only"),
            ("target", "刚复制的内容不是端口或本机地址", "What you copied is not a port or an address on this Mac"),
        ]
        guard let match = known.first(where: { error.contains($0.0) }) else { return error }
        return t(match.1, match.2)
    }

    // MARK: Menu

    func menuNeedsUpdate(_ menu: NSMenu) { draw() }

    private func draw() {
        let (mark, title) = summary()
        item.button?.image = mark.image(title)
        item.button?.toolTip = t("柱云：", "Pillars: ") + title
        menu.removeAllItems()
        contents(title).forEach(menu.addItem)
    }

    private var people: [Answer.State.Person] { (state?.status.shares ?? []).flatMap { $0.people ?? [] } }

    private func summary() -> (Mark, String) {
        if stopped { return (.problem, t("分享程序停止了，没有分享任何东西", "The sharing program stopped. Nothing is shared")) }
        guard let state else { return (.connecting, t("正在启动…", "Starting…")) }
        if !state.joined { return (.new, t("还没有接入网络", "Not joined yet")) }
        let watching = people.filter(\.watching).count
        switch state.status.state {
        case "connected":
            let open = (state.status.shares ?? []).compactMap(\.public)
            if watching == 0 && !open.isEmpty {
                return (open.contains(where: \.watching) ? .watching : .connected, t("已连接，有 \(open.count) 个网页对所有人公开", "Connected. Pages open to everyone: \(open.count)"))
            }
            if watching > 0 { return (.watching, t("\(watching) 人正在看", "\(watching) viewing now")) }
            if state.shares.isEmpty { return (.connected, t("已连接，没有分享任何东西", "Connected. Nothing is shared")) }
            return (.connected, t("已连接，现在没有人在看", "Connected. Nobody is viewing"))
        case "connecting": return (.connecting, t("正在连接…", "Connecting…"))
        case "removed": return (.problem, t("管理员移除了这台电脑", "The operator removed this computer"))
        default: return (.off, t("已断开，没有分享任何东西", "Disconnected. Nothing is shared"))
        }
    }

    private func contents(_ title: String) -> [NSMenuItem] {
        var items: [NSMenuItem] = [Item(title)]
        if let working { items.append(Item(working)) }
        if let note { items.append(Item("✓ " + note)) }
        if let text = problem ?? state?.failure.map(explain) { items.append(Item("⚠︎ " + text)) }
        items.append(.separator())
        if stopped {
            items.append(Item(t("重新启动", "Start again")) { [weak self] in self?.launch() })
        } else if let state, working == nil {
            items += state.joined ? joined(state) : state.signingIn == true ? [
                Item(t("请在浏览器里完成登录", "Finish signing in in your browser")),
                Item(t("重新打开登录页", "Open the sign-in page again")) { [weak self] in self?.signIn() },
                Item(t("取消登录", "Cancel")) { [weak self] in self?.act(["do": "cancel"], t("正在取消…", "Cancelling…")) },
            ] : [
                Item(t("用账户登录…", "Sign in…")) { [weak self] in self?.signIn() },
                Item(t("用刚复制的邀请码接入", "Join with the copied invitation code")) { [weak self] in
                    self?.act(["do": "join", "code": self?.copied() ?? ""], t("正在接入…", "Joining…"))
                },
                Item(t("接入后，要你自己选出服务才会分享", "Nothing is shared until you pick a service")),
            ]
        }
        items.append(.separator())
        let login = Item(t("登录时打开", "Open at login")) { [weak self] in self?.toggleLogin() }
        login.state = SMAppService.mainApp.status == .enabled ? .on : .off
        items.append(login)
        items.append(Item(t("停止分享并退出", "Stop sharing and quit"), key: "q") { NSApp.terminate(nil) })
        return items
    }

    // MARK: The network's own state

    /// The network sends this for the computer's identity. Nothing on this Mac reads a cluster.
    private func networkItem() -> NSMenuItem {
        let read = { [weak self] in _ = self?.act(["do": "network"], t("正在读取…", "Reading…")) }
        var items: [NSMenuItem] = [Item(t("读取状态", "Read its state"), read)]
        if let network {
            items = [
                Item(t("更新于 ", "As of ") + Self.clock(network.at)),
                part(t("网络体检", "Network check"), network.paths), part(t("集群信任", "Cluster trust"), network.trust), part(t("公网入口", "Public entrances"), network.edges),
                .separator(), Item(t("重新读取", "Read again"), read),
            ]
        }
        return Item(t("云端网络（只看不改）", "Cloud network (read only)"), items: items)
    }

    private func part(_ title: String, _ part: Answer.Network.Part) -> NSMenuItem {
        let items = part.items ?? []
        switch part.state {
        case "absent": return Item(title + t("：没有安装", ": not installed"))
        case "forbidden": return Item(title + t("：没有查看权限", ": no permission to read"))
        case "read" where items.isEmpty: return Item(title + t("：没有内容", ": nothing there"))
        case "read": break
        default: return Item(title + t("：没有读到", ": could not be read"))
        }
        let count = { (state: String) in items.filter { $0.state == state }.count }
        let summary = [("ok", t("正常", "fine")), ("problem", t("有问题", "with problems")), ("unknown", t("未知", "unknown")), ("off", t("已停用", "off"))]
            .filter { count($0.0) > 0 }.map { chinese ? "\(count($0.0)) 个\($0.1)" : "\(count($0.0)) \($0.1)" }.joined(separator: chinese ? "，" : ", ")
        return Item(title + t("：", ": ") + summary, items: items.map { item in
            var text = (["ok": "● ", "problem": "⚠︎ ", "off": "– "][item.state] ?? "? ") + item.name
            if item.state != "ok", let detail = item.detail { text += t("：", ": ") + Self.reason(detail) }
            if let millis = item.millis { text += t("，\(millis) 毫秒", ", \(millis) ms") }
            if let total = item.total { text += t("，\(item.ready ?? 0)/\(total) 个服务可用", ", \(item.ready ?? 0)/\(total) services ready") }
            return Item(text)
        } + (part.more.map { [Item(t("还有 \($0) 个没有列出", "\($0) more not listed"))] } ?? []))
    }

    private static func reason(_ word: String) -> String {
        let known: [String: (String, String)] = [
            "NoEvidence": ("还没有测量数据", "not measured yet"), "EvidenceExpired": ("测量数据过期了", "the measurement is out of date"),
            "RequiredEvidenceUnavailable": ("缺少测量数据", "measurements are missing"), "TLSFailedOrIncomplete": ("加密连接测试没有完成", "the encrypted connection test did not finish"),
            "NoConnectionEvidence": ("已互信，没有近期的连接数据", "trusted, no recent connection data"), "NotConnected": ("已互信，但现在没连上", "trusted, but not connected now"),
            "NotConfirmed": ("还没有双方确认", "not confirmed by both sides"), "Suspended": ("已暂停", "suspended"), "Disabled": ("已关闭", "turned off"), "Draining": ("正在停用", "being drained"),
        ]
        return known[word].map { t($0.0, $0.1) } ?? word
    }

    private func signIn() { act(["do": "signin"], t("正在打开浏览器…", "Opening your browser…")) }

    private func joined(_ state: Answer.State) -> [NSMenuItem] {
        if state.status.state == "removed" {
            return [Item(t("清除旧身份，以便重新接入", "Clear the old identity to join again")) { [weak self] in self?.act(["do": "leave"], t("正在清除…", "Clearing…")) }]
        }
        var items: [NSMenuItem] = []
        if let node = state.node { items.append(Item(t("这台电脑：", "This computer: ") + node)) }
        if let account = state.account { items.append(Item(t("账户：", "Account: ") + account)) }
        items += state.shares.map { share($0, state) }
        items.append(Item(t("分享一个服务", "Share a service"), items: choices(state)))
        if state.status.mayLook == true { items.append(networkItem()) }
        items.append(.separator())
        if ["connected", "connecting"].contains(state.status.state) {
            items.append(Item(t("全部断开", "Disconnect")) { [weak self] in self?.act(["do": "stop"], t("正在断开…", "Disconnecting…")) })
        } else {
            items.append(Item(t("连接", "Connect")) { [weak self] in self?.act(["do": "start"], t("正在连接…", "Connecting…")) })
        }
        items.append(Item(t("永久退出这个网络", "Leave this network for good"), items: [
            Item(state.account != nil ? t("以后可以重新登录接入", "You can sign in again later") : t("再次接入需要新的邀请码", "Returning needs a new invitation")),
            Item(t("确认：删除这台电脑的身份和分享", "Confirm: delete this computer's identity and shares")) { [weak self] in
                self?.act(["do": "leave"], t("正在退出网络…", "Leaving…"))
            },
        ]))
        return items
    }

    private func share(_ share: Answer.State.Share, _ state: Answer.State) -> NSMenuItem {
        let status = state.status.shares?.first { $0.name == share.name }
        let approved = status?.state == "approved", people = status?.people ?? [], watching = people.filter(\.watching).count
        let mine = state.account != nil || state.status.mayPublish == true // whoever may give out links
        let summary = state.down?.contains(share.name) == true ? t("服务没有运行", "not running") :
            status?.public != nil ? t("任何人都能打开", "open to everyone") :
            !approved && mine ? t("还没有人能打开", "nobody can open it yet") :
            !approved ? t("等管理员批准", "waiting for the operator") :
            watching > 0 ? t("\(watching) 人正在看", "\(watching) viewing") : mine ? t("\(people.count) 条链接有效", people.count == 1 ? "1 link" : "\(people.count) links") : t("已批准", "approved")
        var items: [NSMenuItem] = [Item(share.target)]
        if approved && status?.access != "people" { items.append(Item(t("网络里的程序可以使用", "Programs in the network can use it"))) }
        items += people.map { Item(($0.watching ? "● " : "○ ") + person($0.name) + ($0.watching ? t("，正在看", ", viewing") : "")) }
        items.append(.separator())
        if mine {
            items.append(Item(t("复制给一个人的链接", "Copy a link for one person")) { [weak self] in self?.act(["do": "link", "name": share.name], t("正在生成链接…", "Making a link…")) })
            items.append(Item(t("每人一条，只认第一个打开的浏览器，最长 7 天", "One each. It stays with the first browser, for up to 7 days")))
            if approved { items.append(Item(t("收回所有链接", "Take back all links")) { [weak self] in self?.act(["do": "unlink", "name": share.name], t("正在收回…", "Taking back…")) }) }
            items.append(.separator())
            items += publicItems(share, status?.public, state)
        }
        items.append(Item(t("停止分享", "Stop sharing")) { [weak self] in self?.act(["do": "unshare", "name": share.name], t("正在停止…", "Stopping…")) })
        return Item("\(share.name)\(t("：", ": "))\(summary)", items: items)
    }

    /// Opening a page to everyone, where the network's operator allows it.
    private func publicItems(_ share: Answer.State.Share, _ open: Answer.State.Public?, _ state: Answer.State) -> [NSMenuItem] {
        guard state.status.mayPublish == true else { return [] }
        if let open {
            return [
                Item(t("任何人都能打开，到 ", "Anyone can open it until ") + Self.clock(open.until)),
                Item(t("复制公开地址", "Copy the public address")) { [weak self] in
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(open.address, forType: .string)
                    self?.note = t("公开地址已复制", "The public address is copied")
                    self?.draw()
                },
                Item(t("停止公开，个人链接仍有效", "Close it to everyone. Personal links stay")) { [weak self] in self?.act(["do": "unpublish", "name": share.name], t("正在停止公开…", "Closing…")) },
                .separator(),
            ]
        }
        // A program that others could take over is never opened to everyone from here.
        if services.contains(where: { share.target == "127.0.0.1:\($0.port)" && $0.sensitive != nil }) { return [] }
        func choice(_ title: String, _ hours: Int) -> NSMenuItem {
            Item(title) { [weak self] in self?.act(["do": "publish", "name": share.name, "hours": hours], t("正在公开…", "Opening to everyone…")) }
        }
        return [Item(t("公开给所有人", "Open to everyone"), items: [
            Item(t("不用链接，任何人都能使用这个网页的全部功能", "Anyone can use everything on this page, without a link")),
            choice(t("公开 1 小时", "For 1 hour"), 1), choice(t("公开 1 天", "For 1 day"), 24), choice(t("公开 7 天", "For 7 days"), 168),
        ]), .separator()]
    }

    private static func clock(_ time: String) -> String {
        guard let date = ISO8601DateFormatter().date(from: time) else { return time }
        return DateFormatter.localizedString(from: date, dateStyle: .short, timeStyle: .short)
    }

    /// The network numbers the people an owner gives links to.
    private func person(_ name: String) -> String { name.hasPrefix("Guest ") ? t("访客 ", "Guest ") + name.dropFirst(6) : name }

    private func choices(_ state: Answer.State) -> [NSMenuItem] {
        let shared = Set(state.shares.map(\.target))
        func choice(_ service: Answer.Service) -> NSMenuItem {
            let title = "\(service.program)  :\(service.port)"
            let ask = { [weak self] (confirm: Bool) in
                self?.act(["do": "share", "name": Self.name(service.program, service.port), "target": String(service.port), "confirmSensitive": confirm], t("正在请求分享…", "Asking to share…"))
            }
            guard let sensitive = service.sensitive else { return Item(title) { ask(false) } }
            return Item("⚠︎ " + title, items: [Item(t("别人可能借此控制这台电脑，或借用它上网", "Others could control this computer or use its connection")),
                                               Item("(\(sensitive))"),
                                               Item(t("我了解风险，仍要分享", "I understand the risk, share it")) { ask(true) }])
        }
        let free = services.filter { !shared.contains("127.0.0.1:\($0.port)") }
        var items = free.filter { $0.app != true }.map(choice)
        if items.isEmpty { items.append(Item(t("没有找到正在运行的服务", "No running service was found"))) }
        let others = free.filter { $0.app == true }
        if !others.isEmpty { items.append(Item(t("应用自己的端口", "Ports of installed apps"), items: others.map(choice))) }
        items.append(.separator())
        items.append(Item(t("用刚复制的端口或地址", "Use the copied port or address")) { [weak self] in
            let target = self?.copied() ?? ""
            self?.act(["do": "share", "name": Self.name("web", Int(target.split(separator: ":").last ?? "") ?? 0), "target": target], t("正在请求分享…", "Asking to share…"))
        })
        items.append(Item(state.account != nil || state.status.mayPublish == true ? t("选好后，再给每个人复制一条链接", "Then copy a link for each person") : t("管理员批准后，对方才能打开", "Others can open it only after the operator approves")))
        return items
    }

    /// Share names allow lowercase letters, digits and hyphens.
    static func name(_ program: String, _ port: Int) -> String {
        let letters = program.lowercased().unicodeScalars.map { ("a"..."z").contains($0) || ("0"..."9").contains($0) ? Character($0) : "-" }
        let word = String(letters).split(separator: "-").joined(separator: "-").prefix(30)
        return "\(word.first?.isLetter == true ? String(word) : "web")-\(port)"
    }

    private func copied() -> String {
        (NSPasteboard.general.string(forType: .string) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private func toggleLogin() {
        do {
            if SMAppService.mainApp.status == .enabled { try SMAppService.mainApp.unregister() } else { try SMAppService.mainApp.register() }
            problem = nil
        } catch { problem = error.localizedDescription }
        draw()
    }

    // MARK: Check

    /// With PILLARS_CHECK set the app prints its menu and ends. If that names a folder,
    /// it also saves the menu bar icons there, to look at them, and prints the menu
    /// for the sample.json in it, which has every part of a menu that is in use.
    private func check() {
        let folder = ProcessInfo.processInfo.environment["PILLARS_CHECK"] ?? ""
        if folder.hasPrefix("/") {
            for mark in Mark.allCases {
                guard let data = mark.image("", side: 144).tiffRepresentation, let bitmap = NSBitmapImageRep(data: data) else { exit(1) }
                do { try bitmap.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: folder + "/\(mark.rawValue).png")) } catch { exit(1) }
            }
        }
        func show(_ menu: NSMenu, _ indent: String) {
            for item in menu.items where !item.isSeparatorItem {
                print(indent + (item.isEnabled ? "" : "- ") + item.title)
                if let submenu = item.submenu { show(submenu, indent + "    ") }
            }
        }
        if NSApp.windows.contains(where: { $0.isVisible && $0.canBecomeMain }) { print("a window is open"); exit(1) }
        print("sandbox: \(ProcessInfo.processInfo.environment["APP_SANDBOX_CONTAINER_ID"] == nil ? "no" : "yes"), found: \(services.map { "\($0.program):\($0.port)" }.joined(separator: " "))")
        print("menu:")
        show(menu, "  ")
        if let data = FileManager.default.contents(atPath: folder + "/sample.json") {
            guard let sample = try? JSONDecoder().decode(Answer.self, from: data), sample.network != nil else { print("the sample is unreadable"); exit(1) }
            (state, services, network) = (sample.state, sample.services ?? [], sample.network)
            draw()
            print("sample menu:")
            show(menu, "  ")
        }
        fflush(stdout)
        NSApp.terminate(nil)
    }
}

let application = NSApplication.shared
let delegate = App()
application.delegate = delegate
application.setActivationPolicy(.accessory)
application.run()
