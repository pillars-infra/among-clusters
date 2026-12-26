// Pillars for iPhone: an owner's computers, who is watching, and links for people.
// It shares nothing from the phone. iOS stops an app soon after the screen locks,
// so a page shared from a phone would keep going away.
import SwiftUI

@main
struct PillarsApp: App {
    @State private var model = Model()

    var body: some Scene {
        WindowGroup { Root().environment(model) }
    }
}

@MainActor @Observable
final class Model {
    private(set) var signedIn = Network.signedIn
    private(set) var overview: Overview?
    private(set) var stale = false // the last question got no answer
    private(set) var busy = false
    var problem: String?

    init() {
        #if DEBUG
        if Sample.wanted { (signedIn, overview) = (!Sample.signedOut, Sample.overview) }
        #endif
    }

    /// Asks again every few seconds while the app is on the screen.
    func watch() async {
        while !Task.isCancelled && signedIn {
            await refresh()
            try? await Task.sleep(for: .seconds(5))
        }
    }

    func refresh() async {
        #if DEBUG
        if Sample.wanted { return }
        #endif
        guard signedIn else { return }
        do {
            let now = try await Network.overview()
            guard signedIn else { return } // signed out in the meantime
            if now != overview { overview = now }
            stale = false
        } catch Problem.signedOut {
            forget()
        } catch {
            if !Task.isCancelled { stale = true }
        }
    }

    func signIn() async {
        await run {
            if try await Network.signIn() { self.signedIn = true }
        }
    }

    func signOut() async {
        await Network.signOut()
        forget()
    }

    func link(_ computer: String, _ share: String) async -> PersonalLink? {
        var link: PersonalLink?
        await run { link = try await Network.link(computer, share) }
        await refresh()
        return link
    }

    func act(_ action: String, computer: String, share: String = "", person: String = "") async {
        await run { try await Network.act(action, computer: computer, share: share, person: person) }
        await refresh()
    }

    private func run(_ work: () async throws -> Void) async {
        guard !busy else { return }
        busy = true
        defer { busy = false }
        do { try await work() } catch Problem.signedOut { forget() } catch { problem = error.localizedDescription }
    }

    private func forget() { (signedIn, overview, stale) = (false, nil, false) }
}

#if DEBUG
/// Made-up computers for pictures and for trying the screens without an account.
enum Sample {
    static let wanted = ProcessInfo.processInfo.environment["PILLARS_SAMPLE"] != nil
    static let signedOut = ProcessInfo.processInfo.environment["PILLARS_SAMPLE"] == "signed-out"
    static let opened = ProcessInfo.processInfo.environment["PILLARS_SAMPLE"] == "computer"
    static let overview = Overview(account: "li.lei@example.com", limit: 3, computers: [
        Computer(name: "mac-k3v9x2qa", online: true, platform: "darwin/arm64", shares: [
            Share(name: "node-3000", offered: true, down: false, open: true, expiresAt: .now + 6 * 86400, people: [
                Person(id: "1", name: "Guest 1", state: "watching", lastSeen: .now),
                Person(id: "2", name: "Guest 2", state: "unopened", lastSeen: nil)], public: nil),
            Share(name: "demo", offered: true, down: true, open: false, expiresAt: nil, people: [], public: nil)]),
        Computer(name: "linux-b7m2c4rd", online: false, platform: "linux/amd64", shares: [])])
}
#endif
