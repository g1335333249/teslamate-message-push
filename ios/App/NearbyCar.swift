import Foundation
@preconcurrency import CoreBluetooth
import LocalAuthentication
import Combine

struct BLEReading: Decodable {
    let Gear, Charging: String
    let DriveMS: Int64?
    let Tires: [InstrumentTire]?
    let Power, Range, Odometer, Remaining, Minutes, Arrival: Double?
    let Speed, Inside, Outside: Double?
    let Battery, Limit, Amps, MaxAmps: Int?
    let Locked, AC, Port: Bool?
    let Open: [String]?
}

private struct BLEReply: Decodable {
    let Note: String
    let OK: Bool
    let State: BLEReading?
}

struct CarAction: Identifiable {
    var id: String { code }
    let code, title: String
    let a, b: Int
    init(_ code: String, _ title: String, _ a: Int = 0, _ b: Int = 0) {
        self.code = code
        self.title = title
        self.a = a
        self.b = b
    }
}

@MainActor
final class NearbyCar: NSObject, ObservableObject {
    enum Phase { case idle, scanning, connecting, linked, verified }
    @Published private(set) var phase = Phase.idle
    @Published private(set) var info = "请在车内准备实体钥匙卡"
    @Published private(set) var keyLabel = ""
    @Published private(set) var reading: BLEReading?
    @Published private(set) var motion: BLEReading?
    @Published private(set) var instruments = false
    @Published private(set) var updated: Date?
    @Published private(set) var history: [String] = []
    @Published private(set) var busy = false
    private let service = CBUUID(string: "00000211-B2D1-43F0-9B88-960CEBF8B91E")
    private let writeID = CBUUID(string: "00000212-B2D1-43F0-9B88-960CEBF8B91E")
    private let notifyID = CBUUID(string: "00000213-B2D1-43F0-9B88-960CEBF8B91E")
    private var scope = ""
    private var key: CarKey?
    private var manager: CBCentralManager?
    private var device: CBPeripheral?
    private var tx: CBCharacteristic?
    private var outgoing = Data()
    private var writing = false
    private var handle: Int32 = 0
    private var pending: CarAction?
    private var pump, timeout, refresh: Task<Void, Never>?
    private var prompt: LAContext?
    private var generation = UUID()

    func prepare(_ scope: String) {
        if scope != self.scope { stop(); history = [] }
        self.scope = scope
        do {
            if let saved = try CarKey.load(scope) {
                keyLabel = "VIN ···\(saved.vin.suffix(6))  /  \(saved.fingerprint)"
                info = "已保存本机钥匙，连接后验证授权"
            } else {
                keyLabel = ""
                info = "请在车内准备实体钥匙卡"
            }
        } catch { info = "无法读取钥匙，请检查本机钥匙串和签名" }
    }

    func authorize(_ action: CarAction, vin: String = "") async {
        guard !busy, !instruments, !scope.isEmpty else { return }
        let token = generation
        busy = true
        refresh?.cancel()
        let auth = LAContext()
        prompt = auth
        let passed = (try? await auth.evaluatePolicy(.deviceOwnerAuthentication,
            localizedReason: "行迹 · " + action.title)) == true
        guard token == generation else { return }
        prompt = nil
        busy = false
        guard passed else { info = "未通过设备验证，未执行操作"; schedule(); return }
        do {
            switch action.code {
            case "forget":
                guard phase == .idle else { return }
                try CarKey.remove(scope)
                keyLabel = ""
                history = []
                info = "已删除本机钥匙，请确认车机也已移除授权"
            case "connect":
                guard phase == .idle else { return }
                if let saved = try CarKey.load(scope) {
                    key = saved
                } else {
                    guard vin.range(of: "^[A-HJ-NPR-Z0-9]{17}$", options: .regularExpression) != nil else {
                        info = "请输入正确的 17 位 VIN"; return
                    }
                    let fresh = CarKey(vin: vin)
                    try fresh.save(scope)
                    key = fresh
                    prepare(scope)
                }
                phase = .scanning
                info = "正在查找匹配的车辆…"
                manager = CBCentralManager(delegate: self, queue: .main)
                timeout = Task { [weak self] in
                    do { try await Task.sleep(for: .seconds(30)) } catch { return }
                    self?.stop("连接超时，请确认 VIN、靠近车辆并唤醒车机")
                }
            default:
                guard phase == .verified || (phase == .linked && action.code == "pair") else { return }
                run(action)
            }
        } catch { info = "钥匙串操作失败，请检查锁屏密码和应用签名" }
    }

    func stop(_ reason: String = "连接已关闭") {
        generation = UUID()
        prompt?.invalidate()
        prompt = nil
        timeout?.cancel()
        refresh?.cancel()
        pump?.cancel()
        if handle != 0 { MileClose(handle) }
        handle = 0
        manager?.delegate = nil
        if manager?.isScanning == true { manager?.stopScan() }
        device?.delegate = nil
        if let device { manager?.cancelPeripheralConnection(device) }
        manager = nil
        device = nil
        tx = nil
        key = nil
        outgoing = Data()
        writing = false
        instruments = false
        motion = nil
        reading = nil
        updated = nil
        info = reason
        if let pending, !["read", "motion", "verify"].contains(pending.code) {
            info += "，操作结果未知，请检查车辆"
            record(pending.title + " · 结果未知")
        }
        pending = nil
        busy = false
        phase = .idle
    }

    func centralManagerDidUpdateState(_ central: CBCentralManager) {
        guard central === manager else { return }
        switch central.state {
        case .poweredOn:
            if phase == .scanning { central.scanForPeripherals(withServices: nil) }
        case .unauthorized: stop("请在系统设置中允许行迹使用蓝牙")
        case .unsupported: stop("此设备不支持低功耗蓝牙")
        case .poweredOff: stop("请先打开蓝牙")
        case .unknown: break
        default: stop("蓝牙不可用，请重新连接")
        }
    }

    func centralManager(_ central: CBCentralManager, didDiscover peripheral: CBPeripheral,
                        advertisementData: [String: Any], rssi RSSI: NSNumber) {
        guard central === manager, phase == .scanning, let key,
              let name = advertisementData[CBAdvertisementDataLocalNameKey] as? String,
              name.caseInsensitiveCompare(key.beacon) == .orderedSame else { return }
        central.stopScan()
        device = peripheral
        phase = .connecting
        info = "已发现车辆，正在连接…"
        peripheral.delegate = self
        central.connect(peripheral)
    }

    func centralManager(_ central: CBCentralManager, didConnect peripheral: CBPeripheral) {
        if central === manager, peripheral === device { peripheral.discoverServices([service]) }
    }

    func centralManager(_ central: CBCentralManager, didFailToConnect peripheral: CBPeripheral, error: Error?) {
        if central === manager, peripheral === device { stop("连接失败，请靠近车辆重试") }
    }

    func centralManager(_ central: CBCentralManager, didDisconnectPeripheral peripheral: CBPeripheral, error: Error?) {
        if central === manager, peripheral === device { stop("车辆蓝牙已断开") }
    }

    func peripheral(_ p: CBPeripheral, didDiscoverServices error: Error?) {
        guard p === device else { return }
        guard error == nil, let match = p.services?.first(where: { $0.uuid == service }) else {
            stop("没有找到车控服务"); return
        }
        p.discoverCharacteristics([writeID, notifyID], for: match)
    }

    func peripheral(_ p: CBPeripheral, didDiscoverCharacteristicsFor service: CBService, error: Error?) {
        guard p === device else { return }
        guard error == nil, let chars = service.characteristics,
              let write = chars.first(where: { $0.uuid == writeID && $0.properties.contains(.write) }),
              let notify = chars.first(where: { $0.uuid == notifyID }) else {
            stop("车辆缺少所需蓝牙通道"); return
        }
        tx = write
        p.setNotifyValue(true, for: notify)
    }

    func peripheral(_ p: CBPeripheral, didUpdateNotificationStateFor c: CBCharacteristic, error: Error?) {
        guard p === device, c.uuid == notifyID else { return }
        guard error == nil, c.isNotifying, let key else { stop("无法订阅车辆回复"); return }
        timeout?.cancel()
        handle = key.secret.withUnsafeBytes { MileOpen(key.vin, $0.baseAddress, Int32($0.count)) }
        self.key = nil
        guard handle != 0 else { stop("无法创建本机会话"); return }
        phase = .linked
        verify()
    }

    func peripheral(_ p: CBPeripheral, didUpdateValueFor c: CBCharacteristic, error: Error?) {
        guard p === device, c.uuid == notifyID, handle != 0 else { return }
        guard error == nil, let data = c.value,
              data.withUnsafeBytes({ MileReceive(handle, $0.baseAddress, Int32($0.count)) }) == 1
        else { stop("蓝牙响应异常，请重新连接"); return }
    }

    func peripheral(_ p: CBPeripheral, didWriteValueFor c: CBCharacteristic, error: Error?) {
        guard p === device, c === tx, writing else { return }
        guard error == nil else { stop("蓝牙写入失败"); return }
        writing = false
        if outgoing.isEmpty { MileWritten(handle) } else { writeChunk() }
    }

    private func writeChunk() {
        guard let device, let tx, !writing else { return }
        let size = min(device.maximumWriteValueLength(for: .withResponse), outgoing.count)
        guard size > 0 else { stop("车控通道不可写"); return }
        writing = true
        device.writeValue(outgoing.prefix(size), for: tx, type: .withResponse)
        outgoing.removeFirst(size)
    }

    func confirming(_ shown: Bool) {
        if shown { refresh?.cancel() }
        else if !busy { schedule() }
    }

    func showInstruments(_ visible: Bool) {
        guard phase == .verified, instruments != visible else { return }
        instruments = visible
        refresh?.cancel()
        if !busy { refreshReadings() }
    }

    private func refreshReadings() {
        if instruments, let updated, Date().timeIntervalSince(updated) < 15 {
            run(CarAction("motion", "读取行驶数据"))
        } else {
            update()
        }
    }

    func verify() { run(CarAction("verify", "验证钥匙")) }
    func update() { run(CarAction("read", "读取车况")) }

    private func run(_ action: CarAction) {
        guard !busy, handle != 0 else { return }
        refresh?.cancel()
        guard MileRun(handle, action.code, Int32(action.a), Int32(action.b)) == 1 else {
            stop("会话已过期"); return
        }
        pending = action
        busy = true
        if action.code != "read" && action.code != "motion" { info = action.title + "…" }
        pump = Task { [weak self] in
            let deadline = ContinuousClock.now + .seconds(20)
            while !Task.isCancelled {
                guard ContinuousClock.now < deadline else { self?.stop("连接超时"); return }
                guard self?.poll() == true else { return }
                try? await Task.sleep(for: .milliseconds(20))
            }
        }
    }

    private func poll() -> Bool {
        guard let action = pending else { return false }
        if !writing {
            var bytes = [UInt8](repeating: 0, count: 1026)
            let size = bytes.withUnsafeMutableBytes { MileNext(handle, $0.baseAddress, Int32($0.count)) }
            if size < 0 { stop("蓝牙传输中断"); return false }
            if size > 0 { outgoing = Data(bytes.prefix(Int(size))); writeChunk() }
        }
        guard let raw = MileResult(handle) else { return true }
        defer { MileFree(raw) }
        guard let reply = try? JSONDecoder().decode(BLEReply.self, from: Data(String(cString: raw).utf8)) else {
            stop("车辆回复无法解析"); return false
        }
        pending = nil
        busy = false
        if let reading = reply.State, reply.OK {
            motion = reading
            if action.code != "motion" {
                self.reading = reading
                updated = Date()
            } else if !instruments {
                // Refresh the full control screen after an in-flight fast read.
                update()
                return false
            }
            phase = .verified
            if action.code == "verify" { info = "本机钥匙已验证" }
            schedule()
        } else {
            info = reply.Note
            if ["verify", "read", "motion"].contains(action.code) {
                instruments = false
                motion = nil
                phase = .linked
                reading = nil
                updated = nil
            } else {
                record(action.title + " · " + info)
                if phase == .verified { schedule(after: 1) }
            }
        }
        return false
    }

    private func schedule(after seconds: Int = 6) {
        guard phase == .verified else { return }
        refresh?.cancel()
        let delay = instruments ? Duration.milliseconds(850) : .seconds(seconds)
        refresh = Task { [weak self] in
            do { try await Task.sleep(for: delay) } catch { return }
            guard !Task.isCancelled else { return }
            self?.refreshReadings()
        }
    }

    private func record(_ line: String) {
        history.insert(Date().formatted(date: .omitted, time: .standard) + "  " + line, at: 0)
        history = Array(history.prefix(8))
    }
}

// CoreBluetooth delivers these delegate calls on the .main queue chosen above.
#if compiler(>=6.0)
extension NearbyCar: @preconcurrency CBCentralManagerDelegate, @preconcurrency CBPeripheralDelegate {}
#else
extension NearbyCar: CBCentralManagerDelegate, CBPeripheralDelegate {}
#endif
