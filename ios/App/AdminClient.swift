import Foundation
import Security

enum AccessError: LocalizedError {
    case address, invalidPassword, expired, vault, invalidResponse, message(String)
    var errorDescription: String? {
        switch self {
        case .address: return "请输入 HTTPS 服务地址，可包含 /admin/。请勿填写账号、参数或其他路径。"
        case .invalidPassword: return "密码不正确或已更换，请重新输入。"
        case .expired: return "登录已过期，请重新登录。"
        case .vault: return "无法访问钥匙串，请解锁设备后重试。"
        case .invalidResponse: return "服务返回异常，请检查地址、HTTPS 证书和后台版本。"
        case .message(let text): return text
        }
    }
}

enum Keychain {
    private static func item(_ url: URL) -> [String: Any] {
        [kSecClass as String: kSecClassGenericPassword,
         kSecAttrService as String: (Bundle.main.bundleIdentifier ?? "Mile") + ".admin",
         kSecAttrAccount as String: url.absoluteString,
         kSecAttrSynchronizable as String: false]
    }

    static func read(_ url: URL) throws -> String? {
        var query = item(url)
        query[kSecReturnData as String] = true
        var result: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = result as? Data,
              let password = String(data: data, encoding: .utf8) else { throw AccessError.vault }
        return password
    }

    static func write(_ password: String, for url: URL) throws {
        let query = item(url)
        let attributes: [String: Any] = [
            kSecValueData as String: Data(password.utf8),
            kSecAttrAccessible as String: kSecAttrAccessibleWhenUnlockedThisDeviceOnly
        ]
        var result = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
        if result == errSecItemNotFound {
            result = SecItemAdd(query.merging(attributes) { _, value in value } as CFDictionary, nil)
        }
        guard result == errSecSuccess else { throw AccessError.vault }
    }

    static func forget(_ url: URL) throws {
        let status = SecItemDelete(item(url) as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else { throw AccessError.vault }
    }
}

private final class NoRedirect: NSObject, URLSessionTaskDelegate {
    func urlSession(_ session: URLSession, task: URLSessionTask,
                    willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}

// One ephemeral, origin-bound session per login. The admin cookie never enters Safari.
@MainActor
final class AdminClient {
    let base: URL
    private let session: URLSession
    private var token: String?
    private var renewal: Task<Void, Error>?
    private var closed = false
    var remember = false
    var didExpire: (() -> Void)?
    var savedPassword: (URL) throws -> String? = Keychain.read

    nonisolated static func endpoint(_ address: String) throws -> URL {
        var raw = address.trimmingCharacters(in: .whitespacesAndNewlines)
        if !raw.contains("://") { raw = "https://" + raw }
        guard var c = URLComponents(string: raw), c.scheme?.lowercased() == "https",
              let host = c.host, !host.isEmpty, c.user == nil, c.password == nil,
              c.query == nil, c.fragment == nil, ["", "/", "/admin", "/admin/"].contains(c.percentEncodedPath),
              (1...65535).contains(c.port ?? 443), !raw.contains("\\") else { throw AccessError.address }
        c.scheme = "https"
        c.host = host.lowercased()
        if c.port == 443 { c.port = nil }
        c.path = "/admin/"
        guard let url = c.url else { throw AccessError.address }
        return url
    }

    init(_ base: URL, configuration: URLSessionConfiguration = .ephemeral) {
        self.base = base
        configuration.httpCookieStorage = nil
        configuration.httpShouldSetCookies = false
        configuration.urlCache = nil
        configuration.urlCredentialStorage = nil
        configuration.timeoutIntervalForRequest = 42
        session = URLSession(configuration: configuration, delegate: NoRedirect(), delegateQueue: nil)
    }

    deinit { session.invalidateAndCancel() }

    private func send(_ path: String, _ query: [String: String], _ body: Data?) async throws -> (Data, HTTPURLResponse) {
        guard !closed else { throw CancellationError() }
        guard var c = URLComponents(url: base.appendingPathComponent(path), resolvingAgainstBaseURL: false) else {
            throw AccessError.address
        }
        if !query.isEmpty { c.queryItems = query.map { URLQueryItem(name: $0.key, value: $0.value) } }
        guard let url = c.url else { throw AccessError.address }
        var req = URLRequest(url: url)
        req.setValue("admin", forHTTPHeaderField: "X-TeslaMate")
        if let token, path != "login" { req.setValue("tm_admin=" + token, forHTTPHeaderField: "Cookie") }
        if let body {
            req.httpMethod = "POST"
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = body
        }
        let (data, raw) = try await session.data(for: req)
        guard !closed else { throw CancellationError() }
        guard let response = raw as? HTTPURLResponse else { throw AccessError.invalidResponse }
        switch response.statusCode {
        case 200, 204, 401: return (data, response)
        case 400: throw AccessError.message(String(decoding: data.prefix(512), as: UTF8.self))
        case 403: throw AccessError.message("没有权限或功能已关闭。")
        case 404: throw AccessError.message("未找到内容，请检查服务地址和管理后台是否启用。")
        case 409: throw AccessError.message("状态已发生变化，请刷新重试。")
        case 429: throw AccessError.message("尝试次数过多，请一分钟后再试。")
        case 300..<400: throw AccessError.message("为保护密码，已拒绝跳转。请直接填写最终 HTTPS 地址。")
        default: throw AccessError.message("服务暂不可用（HTTP \(response.statusCode)）")
        }
    }

    func login(_ password: String) async throws {
        let body = try JSONEncoder().encode(["Password":password])
        let (_, response) = try await send("login", [:], body)
        if response.statusCode == 401 { throw AccessError.invalidPassword }
        guard response.statusCode == 204, let header = response.value(forHTTPHeaderField: "Set-Cookie"),
              let cookie = HTTPCookie.cookies(withResponseHeaderFields: ["Set-Cookie":header], for: base)
                .first(where: { $0.name == "tm_admin" && !$0.value.isEmpty }) else {
            throw AccessError.invalidResponse
        }
        token = cookie.value
    }

    private func refreshSession() async throws {
        if let renewal { return try await renewal.value }
        guard remember, let password = try savedPassword(base) else { throw AccessError.expired }
        let task = Task { try await self.login(password) }
        renewal = task
        defer { renewal = nil }
        try await task.value
    }

    func data(_ api: String, _ query: [String:String] = [:], body: Data? = nil) async throws -> Data {
        let initial = token
        let path = "api/" + api
        let (data, response) = try await send(path, query, body)
        if response.statusCode != 401 { return data }
        do {
            // Only retry an explicit pre-handler 401. Never repeat a timed-out expense or notification.
            if token == initial { try await refreshSession() }
            let (retry, status) = try await send(path, query, body)
            if status.statusCode == 401 { throw AccessError.expired }
            return retry
        } catch let error as AccessError {
            switch error {
            case .expired, .invalidPassword: didExpire?()
            default: break
            }
            throw error
        }
    }

    func read<T: Decodable>(_ api: String, _ query: [String:String] = [:], body: Data? = nil) async throws -> T {
        let raw = try await data(api, query, body: body)
        do { return try JSONDecoder().decode(T.self, from: raw) }
        catch { throw AccessError.invalidResponse }
    }

    func close() {
        closed = true
        renewal?.cancel()
        session.invalidateAndCancel()
        token = nil
    }

    func logout() async {
        remember = false
        _ = try? await send("logout", [:], Data("{}".utf8))
        close()
    }
}
