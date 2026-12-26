// What the app asks the network. These are the same questions as on the web page
// "My Pillars"; the network decides what the account may see and do.
import AuthenticationServices
import CryptoKit
import Security
import UIKit

let chinese = Bundle.main.preferredLocalizations.first?.hasPrefix("zh") ?? false
let traditional = Bundle.main.preferredLocalizations.first?.hasPrefix("zh-Hant") ?? false
func t(_ zh: String, _ en: String) -> String {
    guard chinese else { return en }
    guard traditional, let text = zh.applyingTransform(StringTransform("Hans-Hant"), reverse: false) else { return zh }
    return taiwanese.reduce(text) { $0.replacing($1.0, with: $1.1) }
}
/// Where the usual word differs, not only its letters.
private let taiwanese = [("登錄", "登入"), ("鏈接", "連結"), ("訪問", "存取"), ("在線", "在線上"), ("網絡", "網路"), ("賬戶", "帳戶"), ("郵箱", "電子郵件"), ("運行", "執行")]

struct Computer: Decodable, Identifiable, Hashable {
    let name: String, online: Bool, platform: String?, shares: [Share]
    var id: String { name }
    var system: String? {
        ["darwin": "Mac", "windows": "Windows", "linux": "Linux"][platform?.split(separator: "/").first.map(String.init) ?? ""]
    }
}
struct Share: Decodable, Identifiable, Hashable {
    struct Public: Decodable, Hashable { let address: String, until: Date }
    let name: String, offered: Bool, down: Bool?, open: Bool, expiresAt: Date?, people: [Person], `public`: Public?
    var id: String { name }
    var watching: Int { people.filter(\.watching).count }
}
struct Person: Decodable, Identifiable, Hashable {
    let id, name, state: String, lastSeen: Date?
    var watching: Bool { state == "watching" }
}
struct Overview: Decodable, Hashable {
    let account: String, limit: Int, computers: [Computer]
    var watching: Int { computers.flatMap(\.shares).reduce(0) { $0 + $1.watching } }
}
struct PersonalLink: Decodable, Hashable { let name, link: String, expiresAt: Date }

enum Problem: LocalizedError {
    case signedOut, unreachable, unfinished, unverified, refused(String)

    var errorDescription: String? {
        switch self {
        case .signedOut: t("请重新登录", "Sign in again")
        case .unreachable: t("连不上网络，请检查网络后重试", "Cannot reach the network. Check your connection and try again")
        case .unfinished: t("登录没有完成，请再试一次", "The sign-in did not finish. Try again")
        case .unverified: t("这个邮箱还没有验证，验证后再登录", "This email address is not verified. Verify it, then sign in again")
        case .refused(let words):
            if words.contains("no longer in your account") { t("它已经不在你的账户里了", "It is no longer in your account") }
            else if words.contains("people can have a link") { t("这个服务的链接已经发满，请先移除一个人或停止所有人访问", "This service has as many links as it may have. Remove a person or close it first") }
            else if words.contains("not a web page") { t("这不是网页，不能用链接打开", "This is not a web page, so a link cannot open it") }
            else if words.contains("not connected") || words.contains("not shared, or") { t("电脑不在线，等它连上后再试", "The computer is not online. Try again once it is") }
            else { words }
        }
    }
}

@MainActor
struct Network {
    static let address = URL(string: "https://login.pages.amocls.org:8449")!
    private static let scheme = "org.amocls.pillars"
    private static let web: URLSession = {
        // The session is sent by hand from the keychain, never kept in a cookie file.
        let settings = URLSessionConfiguration.ephemeral
        settings.httpShouldSetCookies = false
        settings.httpCookieAcceptPolicy = .never
        settings.timeoutIntervalForRequest = 20
        return URLSession(configuration: settings)
    }()
    private static let decoder: JSONDecoder = {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .custom { decoder in
            let text = try decoder.singleValueContainer().decode(String.self)
            let whole = text.replacing(/\.\d+/, with: "") // Go writes up to nine digits
            guard let date = ISO8601DateFormatter().date(from: whole) else {
                throw DecodingError.dataCorrupted(.init(codingPath: decoder.codingPath, debugDescription: text))
            }
            return date
        }
        return decoder
    }()

    static var signedIn: Bool { Keychain.session != nil }

    static func overview() async throws -> Overview { try decoder.decode(Overview.self, from: await ask("state")) }

    static func link(_ computer: String, _ share: String) async throws -> PersonalLink {
        struct Answer: Decodable { let link: PersonalLink }
        return try decoder.decode(Answer.self, from: await ask("link", ["node": computer, "share": share])).link
    }

    static func act(_ action: String, computer: String, share: String = "", person: String = "") async throws {
        _ = try await ask(action, ["node": computer, "share": share, "person": person])
    }

    /// Forgets the session here even if the network cannot be told.
    static func signOut() async {
        _ = try? await ask("signout")
        Keychain.session = nil
    }

    private static func ask(_ action: String, _ body: [String: String] = [:]) async throws -> Data {
        guard let session = Keychain.session else { throw Problem.signedOut }
        let origin = "https://\(address.host()!):\(address.port!)"
        let (data, response) = try await post(".pillars/mine/\(action)", body, ["Origin": origin, "Cookie": session])
        if response.statusCode == 401 {
            Keychain.session = nil
            throw Problem.signedOut
        }
        try check(data, response)
        return data
    }

    private static func post(_ path: String, _ body: [String: String], _ headers: [String: String] = [:]) async throws -> (Data, HTTPURLResponse) {
        var request = URLRequest(url: address.appending(path: path))
        request.httpMethod = "POST"
        request.httpBody = try JSONEncoder().encode(body)
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        headers.forEach { request.setValue($1, forHTTPHeaderField: $0) }
        do {
            let (data, response) = try await web.data(for: request)
            guard let response = response as? HTTPURLResponse else { throw Problem.unreachable }
            return (data, response)
        } catch is URLError {
            try Task.checkCancellation()
            throw Problem.unreachable
        }
    }

    private static func check(_ data: Data, _ response: HTTPURLResponse) throws {
        guard response.statusCode != 200 else { return }
        struct Refusal: Decodable { let error: String }
        guard let refusal = try? decoder.decode(Refusal.self, from: data) else { throw Problem.unreachable }
        throw Problem.refused(refusal.error)
    }

    /// Shows the provider's page in the system's window. The app never sees the
    /// password; it gets a short-lived code that only this sign-in can use (PKCE).
    /// Returns false if the person closed the window.
    static func signIn() async throws -> Bool {
        let verifier = random(), state = random()
        let challenge = Data(SHA256.hash(data: Data(verifier.utf8))).base64URL
        let start = address.appending(path: ".pillars/mine/app").appending(queryItems: [
            .init(name: "challenge", value: challenge), .init(name: "state", value: state), .init(name: "switch", value: "")])
        let back: URL
        do { back = try await Window().open(start, scheme: scheme) } catch let error as ASWebAuthenticationSessionError where error.code == .canceledLogin { return false }
        let items = URLComponents(url: back, resolvingAgainstBaseURL: false)?.queryItems ?? []
        func value(_ name: String) -> String? { items.first { $0.name == name }?.value }
        guard value("state") == state else { throw Problem.unfinished }
        if value("error") == "unverified" { throw Problem.unverified }
        guard let code = value("code") else { throw Problem.unfinished }
        let (data, response) = try await post(".pillars/mine/app", ["code": code, "verifier": verifier])
        try check(data, response)
        guard let header = response.value(forHTTPHeaderField: "Set-Cookie"), let session = header.split(separator: ";").first else { throw Problem.unfinished }
        Keychain.session = String(session)
        return true
    }

    private static func random() -> String {
        Data((0..<32).map { _ in UInt8.random(in: .min ... .max) }).base64URL // the system's secure generator
    }
}

private extension Data {
    var base64URL: String {
        base64EncodedString().replacing("+", with: "-").replacing("/", with: "_").replacing("=", with: "")
    }
}

@MainActor
private final class Window: NSObject, ASWebAuthenticationPresentationContextProviding {
    private var session: ASWebAuthenticationSession?

    func open(_ address: URL, scheme: String) async throws -> URL {
        defer { session = nil }
        return try await withCheckedThrowingContinuation { done in
            let session = ASWebAuthenticationSession(url: address, callbackURLScheme: scheme) { url, error in
                if let url { done.resume(returning: url) } else { done.resume(throwing: error ?? Problem.unfinished) }
            }
            session.presentationContextProvider = self
            self.session = session
            session.start() // reports a failure to start through the handler above
        }
    }

    func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        return scenes.flatMap(\.windows).first(where: \.isKeyWindow) ?? ASPresentationAnchor()
    }
}

/// The session stays on this iPhone: it is not in backups and not in iCloud.
enum Keychain {
    private static let item: [CFString: Any] = [kSecClass: kSecClassGenericPassword, kSecAttrService: "org.amocls.pillars", kSecAttrAccount: "session"]

    static var session: String? {
        get {
            var found: CFTypeRef?
            let query = item.merging([kSecReturnData: true]) { $1 }
            guard SecItemCopyMatching(query as CFDictionary, &found) == errSecSuccess, let data = found as? Data else { return nil }
            return String(data: data, encoding: .utf8)
        }
        set {
            SecItemDelete(item as CFDictionary)
            guard let newValue else { return }
            let value: [CFString: Any] = [kSecValueData: Data(newValue.utf8), kSecAttrAccessible: kSecAttrAccessibleWhenUnlockedThisDeviceOnly]
            SecItemAdd(item.merging(value) { $1 } as CFDictionary, nil)
        }
    }
}
