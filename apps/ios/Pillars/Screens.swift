import SwiftUI

struct Root: View {
    @Environment(Model.self) private var model
    @Environment(\.scenePhase) private var phase

    var body: some View {
        @Bindable var model = model
        Group {
            if model.signedIn { Computers() } else { Welcome() }
        }
        .task(id: phase == .active && model.signedIn) { if phase == .active { await model.watch() } }
        .alert(t("没有完成", "That did not work"), isPresented: Binding(get: { model.problem != nil }, set: { if !$0 { model.problem = nil } })) {
            Button(t("好", "OK")) {}
        } message: { Text(model.problem ?? "") }
    }
}

struct Welcome: View {
    @Environment(Model.self) private var model

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 28) {
                Image("Logo").resizable().scaledToFit().frame(width: 88).accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 10) {
                    Text(t("随时看管你分享的电脑", "Look after the computers you share")).font(.largeTitle.bold())
                    Text(t("先在电脑上安装 Pillars，再用同一个账户在这里登录。", "Install Pillars on a computer first, then sign in here with the same account.")).foregroundStyle(.secondary)
                }
                VStack(alignment: .leading, spacing: 18) {
                    point(t("看电脑在不在线、谁正在看", "See which computers are online and who is watching"), "eye")
                    point(t("给一个人发专用链接", "Send a personal link to one person"), "link")
                    point(t("随时停止访问", "Stop access at any time"), "hand.raised")
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(28)
        }
        .scrollBounceBehavior(.basedOnSize)
        .safeAreaInset(edge: .bottom) {
            VStack(spacing: 14) {
                Button { Task { await model.signIn() } } label: {
                    Group { if model.busy { ProgressView() } else { Text(t("用账户登录", "Sign in")) } }.frame(maxWidth: .infinity)
                }
                .buttonStyle(.borderedProminent).controlSize(.large).disabled(model.busy)
                Help()
            }
            .padding(.horizontal, 28).padding(.vertical, 14)
            .background(.background)
        }
    }
}

/// Icons differ in width; a fixed column keeps the words in line.
private func point(_ words: String, _ symbol: String) -> some View {
    HStack(alignment: .firstTextBaseline, spacing: 12) {
        Image(systemName: symbol).foregroundStyle(.tint).frame(width: 28).accessibilityHidden(true)
        Text(words)
    }
}

struct Help: View {
    private var site: String { "https://pilrs.org/\(chinese ? "zh-CN" : "en")/download/" }

    var body: some View {
        HStack(spacing: 24) {
            Link(t("帮助", "Help"), destination: URL(string: site + "support/")!)
            Link(t("隐私", "Privacy"), destination: URL(string: site + "privacy/")!)
        }
        .font(.footnote)
    }
}

struct Computers: View {
    @Environment(Model.self) private var model
    @State private var path: [String] = []

    var body: some View {
        NavigationStack(path: $path) {
            List {
                if model.stale { Stale() }
                if let overview = model.overview {
                    Section {
                        ForEach(overview.computers) { computer in
                            NavigationLink(value: computer.name) { ComputerRow(computer: computer) }
                        }
                        if overview.computers.isEmpty {
                            Text(t("还没有接入电脑。在电脑上安装 Pillars，用同一个账户登录，它就会出现在这里。", "No computers yet. Install Pillars on a computer and sign in with the same account, and it appears here.")).foregroundStyle(.secondary)
                        }
                    } header: {
                        Text(overview.watching > 0 ? t("\(overview.watching) 人正在看", "\(overview.watching) watching now") : t("现在没有人在看", "Nobody is watching now"))
                    } footer: {
                        Text(t("已接入 \(overview.computers.count) 台，最多 \(overview.limit) 台", "\(overview.computers.count) of \(overview.limit) computers connected"))
                    }
                } else if !model.stale {
                    HStack { Spacer(); ProgressView(); Spacer() }.listRowBackground(Color.clear)
                }
            }
            .navigationTitle(t("我的电脑", "My computers"))
            .navigationDestination(for: String.self) { ComputerScreen(name: $0) }
            .refreshable { await model.refresh() }
            .toolbar {
                Menu {
                    if let account = model.overview?.account { Section(account) { signOut } } else { signOut }
                    Link(t("输入电脑上显示的代码", "Enter a code shown on a computer"), destination: Network.address)
                } label: { Label(t("账户", "Account"), systemImage: "person.crop.circle") }
            }
        }
        #if DEBUG
        .onAppear { if Sample.opened, let first = model.overview?.computers.first { path = [first.name] } }
        #endif
    }

    private var signOut: some View {
        Button(t("退出登录", "Sign out"), systemImage: "rectangle.portrait.and.arrow.right") { Task { await model.signOut() } }
    }
}

struct Stale: View {
    var body: some View {
        Label(t("暂时连不上，下面可能不是最新情况。", "Cannot reach the network. What you see may be out of date."), systemImage: "wifi.exclamationmark").foregroundStyle(.orange)
    }
}

struct ComputerRow: View {
    let computer: Computer

    var body: some View {
        let watching = computer.shares.reduce(0) { $0 + $1.watching }
        VStack(alignment: .leading, spacing: 4) {
            Text(computer.name).font(.headline)
            HStack(spacing: 6) {
                Circle().fill(computer.online ? .green : .secondary).frame(width: 8, height: 8).accessibilityHidden(true)
                Text([computer.online ? t("在线", "Online") : t("不在线", "Offline"), computer.system,
                      watching > 0 ? t("\(watching) 人正在看", "\(watching) watching") : nil].compactMap { $0 }.joined(separator: " · "))
            }
            .font(.subheadline).foregroundStyle(.secondary)
        }
        .padding(.vertical, 2)
        .accessibilityElement(children: .combine)
    }
}

struct ComputerScreen: View {
    let name: String
    @Environment(Model.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var link: PersonalLink?
    @State private var asking: Question?

    /// Something that cuts people off, so it is asked first.
    struct Question { let title, text, button, action: String; var share = "", person = "" }

    var body: some View {
        let computer = model.overview?.computers.first { $0.name == name }
        List {
            if model.stale { Stale() }
            if let computer {
                if !computer.online {
                    Label(t("不在线，别人现在打不开它分享的内容。", "Offline, so nobody can open what it shares."), systemImage: "moon.zzz")
                }
                ForEach(computer.shares) { service($0, online: computer.online) }
                if computer.shares.isEmpty && computer.online {
                    Text(t("没有分享任何东西。要分享，请在那台电脑上选择服务。", "Nothing is shared. To share something, choose it on that computer.")).foregroundStyle(.secondary)
                }
                Section {
                    Button(t("移除这台电脑", "Remove this computer"), role: .destructive) {
                        asking = Question(title: t("移除 \(name)？", "Remove \(name)?"),
                                          text: t("适合电脑丢失或不再使用的情况。它会立刻断开，全部链接失效。再次接入需要在那台电脑上重新登录。", "For a computer that is lost or no longer used. It is disconnected at once and every link stops working. To return, sign in on that computer again."),
                                          button: t("移除电脑", "Remove computer"), action: "remove-computer")
                    }
                }
            }
        }
        .navigationTitle(name)
        .navigationBarTitleDisplayMode(.inline)
        .disabled(model.busy)
        .refreshable { await model.refresh() }
        .sheet(item: $link) { LinkSheet(link: $0) }
        .alert(asking?.title ?? "", isPresented: Binding(get: { asking != nil }, set: { if !$0 { asking = nil } }), presenting: asking) { question in
            Button(question.button, role: .destructive) { Task { await model.act(question.action, computer: name, share: question.share, person: question.person) } }
            Button(t("取消", "Cancel"), role: .cancel) {}
        } message: { Text($0.text) }
        .onChange(of: computer == nil) { _, gone in if gone { dismiss() } }
    }

    private func service(_ share: Share, online: Bool) -> some View {
        Section {
            if share.down == true {
                Label(t("这个服务没有运行，对方现在打不开。", "This service is not running, so others cannot open it."), systemImage: "exclamationmark.triangle").foregroundStyle(.orange)
            }
            ForEach(share.people) { person in
                PersonRow(person: person).swipeActions { remove(person, share) }.contextMenu { remove(person, share) }
            }
            if share.offered {
                Button(t("给一个人生成链接", "Link for one person"), systemImage: "link") { Task { link = await model.link(name, share.name) } }
            }
            if let page = share.public {
                if let address = URL(string: page.address), address.scheme == "https" { ShareLink(t("发送公开地址", "Send the public address"), item: address) }
                Button(t("停止公开", "Stop public access"), systemImage: "lock", role: .destructive) {
                    asking = Question(title: t("不再公开？", "Stop making it public?"), text: t("只有拿到个人链接的人还能打开。", "Only people with a personal link can still open it."),
                                      button: t("停止公开", "Stop"), action: "private", share: share.name)
                }
                .foregroundStyle(.red) // the icon too
            }
            if share.open {
                Button(t("停止所有人访问", "Close for everyone"), systemImage: "hand.raised", role: .destructive) {
                    asking = Question(title: t("谁都不能再看 \(share.name)？", "Close \(share.name) for everyone?"),
                                      text: t("所有链接立刻失效，正在看的人也会断开。以后可以重新生成链接。", "Every link stops working and people watching are cut off. You can make new links later."),
                                      button: t("全部停止", "Close"), action: "close", share: share.name)
                }
                .foregroundStyle(.red) // the icon too
            }
        } header: {
            Text(share.name).textCase(nil).font(.headline).foregroundStyle(.primary)
        } footer: { Text(summary(share, online: online)) }
    }

    private func remove(_ person: Person, _ share: Share) -> some View {
        Button(t("移除", "Remove"), systemImage: "person.badge.minus") {
            asking = Question(title: t("移除 \(person.name)？", "Remove \(person.name)?"), text: t("对方会立刻看不到这个页面，链接也会失效。", "They lose the page at once, and their link stops working."),
                              button: t("移除", "Remove"), action: "remove-person", share: share.name, person: person.id)
        }
        .tint(.red)
    }

    private func summary(_ share: Share, online: Bool) -> String {
        var parts: [String] = []
        if !share.offered && online { parts.append(t("电脑上已停止分享", "No longer shared on the computer")) }
        else if share.public != nil { parts.append(t("任何人都能打开", "Anyone can open it")) }
        else if !share.open { parts.append(t("还没有人能打开", "Nobody can open it yet")) }
        else { parts.append(t("\(share.people.count) 人可以打开", "\(share.people.count) can open it")) }
        if let end = share.public?.until ?? (share.open ? share.expiresAt : nil) {
            parts.append(t("\(end.relative)到期", "ends \(end.relative)"))
        }
        return parts.joined(separator: " · ")
    }
}

struct PersonRow: View {
    let person: Person

    var body: some View {
        HStack {
            Image(systemName: person.watching ? "eye.fill" : "person").foregroundStyle(person.watching ? .green : .secondary).frame(width: 28)
            VStack(alignment: .leading) {
                Text(person.name)
                Text(person.watching ? t("正在看", "watching now") : person.lastSeen.map { t("\($0.relative)看过", "seen \($0.relative)") } ?? t("还没打开", "has not opened it"))
                    .font(.subheadline).foregroundStyle(.secondary)
            }
        }
        .accessibilityElement(children: .combine)
    }
}

struct LinkSheet: View {
    let link: PersonalLink
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    Text(t("第一个打开它的浏览器会被记住，所以每个人要一条新的，你自己也不要先打开。", "The first browser that opens it is remembered, so make one for each person and do not open it yourself."))
                    Text(t("\(link.expiresAt.relative)到期", "Ends \(link.expiresAt.relative)")).foregroundStyle(.secondary)
                    // As text, so no preview opens the link and spends it.
                    ShareLink(item: link.link, preview: SharePreview(t("柱云链接", "Pillars link"))) { Label(t("发送", "Send"), systemImage: "square.and.arrow.up").frame(maxWidth: .infinity) }
                        .buttonStyle(.borderedProminent).controlSize(.large)
                }
                .padding(24)
            }
            .navigationTitle(t("发给一个人", "For one person"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button(t("完成", "Done")) { dismiss() } } }
        }
        .presentationDetents([.medium, .large])
    }
}

extension PersonalLink: Identifiable { var id: String { link } }

extension Date {
    /// Such as "in 6 days", in the app's language.
    var relative: String {
        let format = RelativeDateTimeFormatter()
        format.locale = Locale(identifier: Bundle.main.preferredLocalizations.first ?? "en")
        return format.localizedString(for: self, relativeTo: .now)
    }
}
