import SwiftUI

struct BluetoothEntry: View {
    let name: String
    let scope: String

    var body: some View {
        NavigationLink {
            BluetoothControl(name: name, scope: scope).id(scope)
        } label: {
            HStack(spacing: 12) {
                Image(systemName: "key.radiowaves.forward.fill")
                    .font(.title3).frame(width: 42, height: 42)
                    .background(Color.forest.opacity(0.12), in: Circle())
                VStack(alignment: .leading, spacing: 4) {
                    Text("蓝牙车控").font(.headline)
                    Text("附近车辆 · 本机钥匙").font(.caption).foregroundStyle(.secondary)
                }
                Spacer()
                Image(systemName: "chevron.right").font(.footnote.bold())
            }
            .foregroundStyle(Color.forest).padding(14)
            .background(Color.panel, in: RoundedRectangle(cornerRadius: 21))
        }.buttonStyle(.plain)
    }
}

struct BluetoothControl: View {
    let name: String
    let scope: String
    @Environment(\.scenePhase) private var scene
    @EnvironmentObject private var garage: Garage
    @StateObject private var car = NearbyCar()
    @State private var vin = ""
    @State private var pending: CarAction?

    @AppStorage private var autoInstruments: Bool

    init(name: String, scope: String) {
        self.name = name
        self.scope = scope
        _autoInstruments = AppStorage(wrappedValue: false, "instruments.auto." + scope)
    }

    private var validVIN: Bool {
        vin.range(of: "^[A-HJ-NPR-Z0-9]{17}$", options: .regularExpression) != nil
    }

    var body: some View {
        ZStack {
            if car.instruments, let full = car.reading, let drive = car.motion {
                let input = InstrumentInput(motion: drive, full: full,
                                            showRoute: garage.overview != nil && !garage.enabled("privacy"))
                InstrumentPanel(input: input) { car.showInstruments(false) }
            } else {
                controlPage
            }
        }
        .background(Color.paper)
        .navigationTitle("蓝牙车控").navigationBarTitleDisplayMode(.inline)
        .toolbar(car.instruments ? .hidden : .visible, for: .navigationBar)
        .toolbar(car.instruments ? .hidden : .automatic, for: .tabBar)
        .scrollDismissesKeyboard(.interactively)
        .onAppear { car.prepare(scope) }
        .onDisappear { pending = nil; car.stop() }
        .onChange(of: scene) { _, phase in
            if phase == .background { pending = nil; car.stop("切到后台，已断开连接") }
        }
        .onChange(of: car.phase) { _, phase in
            pending = nil
            if phase != .idle { vin = "" }
            if phase == .verified, autoInstruments, scene == .active, !garage.locked {
                car.showInstruments(true)
            }
        }
        .onChange(of: pending?.id) { _, value in car.confirming(value != nil) }
        .alert(item: $pending) { action in
            Alert(title: Text(action.title + "？"), message: Text(warning(action)),
                  primaryButton: .default(Text("验证并继续")) {
                      Task { await car.authorize(action, vin: vin) }
                  }, secondaryButton: .cancel(Text("取消")))
        }
    }

    private var controlPage: some View {
        AdaptivePage {
            banner
            if let state = car.reading {
                Button { car.showInstruments(true) } label: {
                    Label("打开蓝牙仪表盘", systemImage: "gauge.with.dots.needle.67percent")
                        .font(.headline).padding(.vertical, 6).frame(maxWidth: .infinity)
                }.buttonStyle(.borderedProminent).disabled(car.busy)
                status(state)
            }
            Panel {
                Toggle("验证后自动进入仪表盘", isOn: $autoInstruments)
                    .font(.subheadline.weight(.medium))
                Text("仅对这辆车生效。手动连接并验证钥匙后自动打开，退出后本次连接不会再次弹出。")
                    .font(.caption).foregroundStyle(.secondary)
            }
        } trailing: {
            if car.phase == .idle { setup }
            if car.phase == .linked { pairing }
            if let state = car.reading { controls(state) }
            if !car.history.isEmpty {
                Panel {
                    Text("本次操作").font(.headline)
                    ForEach(car.history.indices, id: \.self) { i in
                        Text(car.history[i]).font(.footnote.monospacedDigit())
                    }
                }
            }
            Text("仅在车控页和蓝牙仪表盘前台连接。离开或锁屏即断开，已发送的操作无法撤回。请保留实体钥匙卡。")
                .font(.caption).foregroundStyle(.secondary)
        }
    }

    private func warning(_ action: CarAction) -> String {
        switch action.code {
        case "forget": return "请先在车机「车锁」里移除对应钥匙。删除本机私钥后无法恢复。"
        case "pair": return "将为 \(name) 申请驾驶员钥匙。请备好已授权的实体钥匙卡。申请发出后立即在车内刷卡，再核对车机上的添加请求。"
        case "connect": return "确认 \(name) 的 VIN 尾号为 \(vin.suffix(6))。私钥只保存在本机钥匙串。"
        default: return "\(name) · \(car.keyLabel)\n请确认车辆已安全停稳，周围无人和障碍物。将重新读取 P 挡后发送。"
        }
    }

    private var banner: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Label(name, systemImage: "car.side.fill").font(.headline)
                Spacer()
                if car.busy || car.phase == .scanning || car.phase == .connecting {
                    ProgressView().tint(.glow)
                }
                Text(car.phase == .verified ? "已验证" : "蓝牙直连")
                    .font(.caption.bold()).foregroundStyle(Color.glow)
            }
            if !car.keyLabel.isEmpty { Text(car.keyLabel).font(.caption.monospaced()).foregroundStyle(.white.opacity(0.8)) }
            Text(car.info).font(.subheadline.weight(.medium)).fixedSize(horizontal: false, vertical: true)
            if car.phase != .idle {
                HStack {
                    if car.phase == .verified { Button("刷新车况") { car.update() }.disabled(car.busy) }
                    Spacer()
                    Button("断开连接") { car.stop() }
                }.buttonStyle(.bordered).tint(.glow)
            }
        }
        .foregroundStyle(.white).padding(20)
        .background { ZStack { Color.ink; Contours() } }
        .clipShape(RoundedRectangle(cornerRadius: 24))
    }

    private var setup: some View {
        Panel {
            Label("本机钥匙", systemImage: "key.fill").font(.headline)
            if car.keyLabel.isEmpty {
                Text("输入这辆车的 17 位 VIN，可在车机「软件」页面查看。首次连接需要实体钥匙卡。")
                    .font(.subheadline).foregroundStyle(.secondary)
                TextField("车辆识别码 VIN", text: $vin)
                    .textInputAutocapitalization(.characters).keyboardType(.asciiCapable)
                    .autocorrectionDisabled().font(.body.monospaced()).textFieldStyle(.roundedBorder)
                    .onChange(of: vin) { _, value in vin = value.uppercased().trimmingCharacters(in: .whitespacesAndNewlines) }
                Button("创建本机钥匙并连接") { pending = CarAction("connect", "创建钥匙并连接") }
                    .buttonStyle(.borderedProminent).disabled(!validVIN)
            } else {
                Button("连接附近车辆") {
                    Task { await car.authorize(CarAction("connect", "连接附近车辆")) }
                }.buttonStyle(.borderedProminent)
                Button("删除本机钥匙", role: .destructive) { pending = CarAction("forget", "删除本机钥匙") }.font(.footnote)
            }
        }.disabled(car.busy)
    }

    private var pairing: some View {
        Panel {
            Text("车机授权").font(.headline)
            VStack(alignment: .leading, spacing: 8) {
                Label("申请配对并完成手机验证。", systemImage: "1.circle")
                Label("显示已发送后立即刷实体卡，无需等车机提示。", systemImage: "2.circle.fill")
                    .foregroundStyle(Color.forest).fontWeight(.semibold)
                Label("在车机上确认添加钥匙，再回到这里验证。", systemImage: "3.circle")
            }.font(.subheadline).fixedSize(horizontal: false, vertical: true)
            Text("已在车机授权过的钥匙可直接验证。").font(.caption).foregroundStyle(.secondary)
            Button("申请配对") { pending = CarAction("pair", "申请配对") }.buttonStyle(.bordered)
            Button("已在车机批准，验证钥匙") { car.verify() }.buttonStyle(.borderedProminent)
        }.disabled(car.busy)
    }

    @ViewBuilder
    private func controls(_ s: BLEReading) -> some View {
        Group {
            Panel {
                Label("常用控制", systemImage: "switch.2").font(.headline)
                LazyVGrid(columns: [GridItem(.adaptive(minimum: 124))], spacing: 10) {
                    tile("lock", "锁车", "lock.fill")
                    tile("unlock", "解锁", "lock.open.fill")
                    tile("acOn", "开启空调", "fan.fill")
                    tile("acOff", "关闭空调", "fan.slash")
                    tile("flash", "闪灯", "headlight.high.beam.fill")
                    tile("horn", "鸣笛", "speaker.wave.3.fill")
                    tile("frunk", "打开前备箱", "car.side.front.open")
                    tile("trunk", "打开后备箱", "car.side.rear.open")
                    tile("closeTrunk", "关闭后备箱", "car.side.fill")
                }
                Text("前备箱需手动关闭。操作行李箱前，请确保人员及物品远离开合区域。")
                    .font(.caption).foregroundStyle(.secondary)
            }
            BluetoothComfort(reading: s, pending: $pending)
        }.disabled(car.busy || s.Gear != "P" || (s.Speed ?? 0) != 0)
    }

    private func tile(_ code: String, _ title: String, _ icon: String) -> some View {
        Button { pending = CarAction(code, title) } label: {
            VStack(spacing: 7) {
                Image(systemName: icon).font(.title3)
                Text(title).font(.subheadline.weight(.medium))
            }.frame(maxWidth: .infinity, minHeight: 74)
                .background(Color.forest.opacity(0.08), in: RoundedRectangle(cornerRadius: 15))
        }
    }

    private func status(_ s: BLEReading) -> some View {
        Panel {
            HStack {
                Text("蓝牙车况").font(.headline)
                Spacer()
                if let time = car.updated { Text(time, style: .time).font(.caption).foregroundStyle(.secondary) }
            }
            HStack {
                Metric(label: "电量", value: s.Battery.map(String.init) ?? "—", unit: "%")
                Metric(label: "挡位", value: s.Gear)
                Metric(label: "车速", value: s.Speed.map { String(format: "%.0f", $0) } ?? "—", unit: "km/h")
            }
            HStack {
                Metric(label: "车锁", value: s.Locked.map { $0 ? "已锁" : "未锁" } ?? "—")
                Metric(label: "车内", value: s.Inside.map { String(format: "%.1f", $0) } ?? "—", unit: "°C")
                Metric(label: "车外", value: s.Outside.map { String(format: "%.1f", $0) } ?? "—", unit: "°C")
            }
            if let open = s.Open, !open.isEmpty {
                Label(open.joined(separator: "、") + "未关", systemImage: "exclamationmark.triangle.fill").foregroundStyle(.orange)
            }
            if s.Gear != "P" { Text("未确认 P 挡，控制已禁用").foregroundStyle(.orange) }
        }
    }
}
