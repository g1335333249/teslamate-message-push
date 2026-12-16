import SwiftUI
import LocalAuthentication

@MainActor
final class Garage: ObservableObject {
    @Published private(set) var overview: Overview?
    @Published private(set) var week: [WeekDay] = []
    @Published private(set) var client: AdminClient?
    @Published var selected = 0
    @Published var busy = false
    @Published var error: String?
    @Published var notice: String?
    @Published var locked = false
    @Published var requiresUnlock = UserDefaults.standard.bool(forKey: "unlock")
    @Published var period = Period(today: "")
    private var didStart = false
    private var refreshing = false
    private var authenticating = false
    private var lastWeek = Date.distantPast

    var car: Vehicle? { overview?.cars.first { $0.id == selected } }
    var today: String { String((overview?.now ?? "").prefix(10)) }
    var address: String { UserDefaults.standard.string(forKey: "address") ?? "" }
    var saved: Bool { UserDefaults.standard.bool(forKey: "remember") }
    func enabled(_ key: String) -> Bool { overview?.flags[key] == true }

    func start() async {
        guard !didStart else { return }
        didStart = true
        guard saved else { return }
        if requiresUnlock {
            locked = true
            await unlock()
        } else {
            await restore()
        }
    }

    private func restore() async {
        guard saved, !address.isEmpty else { return }
        do {
            guard let password = try Keychain.read(AdminClient.endpoint(address)) else {
                UserDefaults.standard.set(false, forKey: "remember")
                return
            }
            await signIn(address: address, password: password, remember: true)
        } catch { self.error = error.localizedDescription }
    }

    func signIn(address: String, password: String, remember: Bool) async {
        guard !busy else { return }
        busy = true
        defer { busy = false }
        error = nil
        do {
            let url = try AdminClient.endpoint(address)
            let service = AdminClient(url)
            try await service.login(password)
            let snapshot: Overview = try await service.read("overview")
            if saved, let previous = try? AdminClient.endpoint(self.address), previous != url || !remember {
                try Keychain.forget(previous)
            }
            if remember { try Keychain.write(password, for: url) }
            UserDefaults.standard.set(url.absoluteString, forKey: "address")
            UserDefaults.standard.set(remember, forKey: "remember")
            service.remember = remember
            service.didExpire = { [weak self, weak service] in
                guard let self, let service, self.client === service else { return }
                self.clear()
                self.error = "登录已失效，请重新输入管理密码。"
            }
            client = service
            apply(snapshot)
            period = Period(today: today)
        } catch AccessError.invalidPassword {
            if saved, let url = try? AdminClient.endpoint(address), url.absoluteString == self.address {
                erase()
            }
            error = AccessError.invalidPassword.localizedDescription
        } catch { self.error = error.localizedDescription }
    }

    private func apply(_ snapshot: Overview) {
        overview = snapshot
        if !snapshot.cars.contains(where: { $0.id == selected }) {
            selected = snapshot.cars.first?.id ?? 0
        }
    }

    func refresh(force: Bool = false) async {
        guard let service = client, !refreshing, !locked else { return }
        refreshing = true
        defer { refreshing = false }
        do {
            let value: Overview = try await service.read("overview")
            guard service === client else { return }
            apply(value)
            notice = nil
            if force || Date().timeIntervalSince(lastWeek) > 180 { await refreshWeek() }
        } catch {
            if !Task.isCancelled, service === client { notice = error.localizedDescription }
        }
    }

    func refreshWeek() async {
        guard let service = client, selected > 0, !locked else { return }
        let id = selected
        do {
            let value: [WeekDay] = try await service.read("week", ["car":String(id)])
            guard id == selected, client === service else { return }
            week = value
            lastWeek = Date()
        } catch {
            if !Task.isCancelled, id == selected, service === client { notice = error.localizedDescription }
        }
    }

    func select(_ id: Int) {
        guard id != selected else { return }
        week = []
        lastWeek = .distantPast
        selected = id
    }

    func erase() {
        UserDefaults.standard.set(false, forKey: "remember")
        client?.remember = false
        if let url = try? AdminClient.endpoint(address) {
            do { try Keychain.forget(url) }
            catch { self.error = "未能清除钥匙串，请解锁设备后重试。" }
        }
    }

    private func clear() {
        erase()
        client?.close()
        client = nil
        overview = nil
        week = []
        notice = nil
        selected = 0
        locked = false
        lastWeek = .distantPast
    }

    func signOut() {
        let service = client
        client = nil
        clear()
        if let service { Task { await service.logout() } }
    }

    func setLock(_ flag: Bool) async {
        if flag, !(await verify()) { return }
        requiresUnlock = flag
        UserDefaults.standard.set(flag, forKey: "unlock")
    }

    private func verify() async -> Bool {
        guard !authenticating else { return false }
        authenticating = true
        defer { authenticating = false }
        let context = LAContext()
        return (try? await context.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: "解锁行迹，查看你的车辆数据")) == true
    }

    func unlock() async {
        guard locked, await verify(), locked else { return }
        locked = false
        if overview == nil { await restore() }
    }
}

@main
struct MileApp: App {
    @StateObject private var garage = Garage()
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup {
            ZStack {
                if garage.overview != nil {
                    MainTabs()
                        .task(id: garage.selected) { await garage.refreshWeek() }
                        .task(id: phase) {
                            guard phase == .active else { return }
                            while !Task.isCancelled {
                                try? await Task.sleep(for: .seconds(10))
                                guard !Task.isCancelled else { return }
                                await garage.refresh()
                            }
                        }
                } else { SignIn() }
            }
            .privacyShield()
            .environmentObject(garage)
            .tint(Color.forest)
            .task { await garage.start() }
            .onChange(of: phase) { _, next in
                if next == .background && garage.requiresUnlock && garage.overview != nil {
                    garage.locked = true
                } else if next == .active && garage.locked {
                    Task { await garage.unlock() }
                }
            }
        }
    }
}

// Sheets present above the main view, so protect their contents independently.
private struct PrivacyShield: ViewModifier {
    @EnvironmentObject var garage: Garage
    @Environment(\.scenePhase) var phase

    func body(content: Content) -> some View {
        let covered = phase != .active || garage.locked
        content
            .allowsHitTesting(!covered)
            .accessibilityHidden(covered)
            .overlay {
                if covered {
                    ZStack {
                        Color.ink.ignoresSafeArea()
                        VStack(spacing: 24) {
                            Emblem()
                            if garage.locked && phase == .active {
                                Button("解锁行迹") { Task { await garage.unlock() } }
                                    .buttonStyle(.borderedProminent)
                                    .tint(Color(red: 0, green: 0.43, blue: 0.38))
                                Button("退出并清除密码", role: .destructive) { garage.signOut() }
                            }
                        }
                    }
                }
            }
    }
}

extension View {
    func privacyShield() -> some View { modifier(PrivacyShield()) }
}
