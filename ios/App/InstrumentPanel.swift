import SwiftUI
import UIKit

// Keep source timestamps separate from UI refresh time. A successful HTTP
// poll or a delayed Bluetooth reply does not make an old speed sample new.
struct InstrumentInput {
    let bluetooth: Bool
    var timestamp: Int64?
    var speed, power, range, inside, outside, odometer, trip: Double?
    var battery: Int?
    var gear: String?
    var remaining, minutes, arrival: Double?
    var status: String
    var tires: [InstrumentTire] = []
    var samples: [PowerSample] = []

    init(motion: BLEReading, full: BLEReading, showRoute: Bool) {
        bluetooth = true
        timestamp = motion.DriveMS
        speed = motion.Speed
        power = motion.Power
        gear = motion.Gear
        odometer = motion.Odometer
        battery = full.Battery
        range = full.Range
        inside = full.Inside
        outside = full.Outside
        status = "等待车辆采样"
        tires = full.Tires ?? []
        if let time = motion.DriveMS {
            samples = [PowerSample(time: time, kw: motion.Power)]
        }
        if showRoute {
            remaining = motion.Remaining
            minutes = motion.Minutes
            arrival = motion.Arrival
        }
    }

    init(car: Vehicle, connected: Bool, showRoute: Bool) {
        bluetooth = false
        status = "采集已断开"
        guard connected, !car.offline else { return }
        battery = car.battery
        range = car.range
        inside = car.inside
        outside = car.outside
        odometer = car.km
        status = car.status
        if let live = car.live {
            tires = InstrumentTire.wheels(values: live.tires, timestamps: live.tireTimes, warnings: live.tireWarnings)
        }
        guard car.state == "driving" else { return }
        trip = car.live?.distance
        status = "暂无行程采样"
        guard showRoute, let point = car.live?.path?.last else { return }
        timestamp = point.t
        speed = point.s
        power = point.gap == true ? nil : point.w
        samples = car.live?.powerHistory
            ?? car.live?.path?.map { PowerSample(time: $0.t, kw: $0.w, gap: $0.gap == true) } ?? []
        remaining = car.live?.remaining
        minutes = car.live?.minutes
        arrival = car.live?.arrival
    }

    func age(_ now: Date) -> Int? {
        guard let timestamp else { return nil }
        let seconds = now.timeIntervalSince1970 - Double(timestamp) / 1000
        guard seconds >= -2, seconds <= (bluetooth ? 3 : 12) else { return nil }
        return max(0, Int(seconds))
    }
}

struct GarageInstruments: View {
    @EnvironmentObject private var garage: Garage
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        if let car = garage.car {
            let input = InstrumentInput(car: car, connected: garage.overview?.connected == true && garage.notice == nil,
                                        showRoute: !garage.enabled("privacy") && garage.enabled("maps"))
            InstrumentPanel(input: input) { dismiss() }
        } else {
            Button("返回车库") { dismiss() }
        }
    }
}

struct InstrumentPanel: View {
    let input: InstrumentInput
    let close: () -> Void
    @Environment(\.scenePhase) private var phase
    @EnvironmentObject private var garage: Garage
    @AppStorage("instrumentTheme") private var theme = InstrumentTheme.minimal
    @AppStorage("instrumentDetail") private var detailPanel = InstrumentDetail.route
    @State private var history = PowerHistory()
    @State private var mirror = false
    @State private var keepAwake = false
    @State private var priorIdleSetting: Bool?

    private var tireAlerts: String {
        InstrumentTire.positions.indices.compactMap { i in
            input.tires.indices.contains(i) && input.tires[i].warning ? InstrumentTire.positions[i] : nil
        }.joined(separator: "、")
    }

    var body: some View {
        GeometryReader { proxy in
            TimelineView(.periodic(from: .now, by: 0.5)) { tick in
                let age = input.age(tick.date)
                if mirror {
                    hud(age, size: proxy.size)
                } else {
                    panel(age, now: tick.date, size: proxy.size)
                }
            }
        }
        .fontDesign(.rounded).monospacedDigit()
        .foregroundStyle(theme.text).lineLimit(1).minimumScaleFactor(0.6)
        .background {
            if mirror { Color.black.ignoresSafeArea() }
            else { theme.background.ignoresSafeArea() }
        }
        .preferredColorScheme(.dark)
        .statusBarHidden()
        .onChange(of: input.samples, initial: true) { _, batch in
            history.receive(batch, bluetooth: input.bluetooth, now: Int64(Date().timeIntervalSince1970 * 1000))
        }
        .onChange(of: keepAwake) { _, _ in updateIdleTimer() }
        .onChange(of: phase) { _, next in
            if next == .background { mirror = false }
            updateIdleTimer()
        }
        .onChange(of: garage.locked) { _, _ in updateIdleTimer() }
        .onDisappear { restoreIdleTimer() }
    }

    private func panel(_ age: Int?, now: Date, size: CGSize) -> some View {
        let wide = size.width > size.height && size.width >= 480
        let short = size.height < 335
        return VStack(spacing: short ? 3 : 10) {
            header(age, now)
            if wide {
                HStack(spacing: 10) {
                    energy
                    speedometer(age != nil, height: size.height - 95)
                        .frame(width: size.width * 0.39)
                    instruments(age != nil, now: now)
                }
            } else {
                speedometer(age != nil, height: size.height * 0.43)
                HStack(spacing: 10) {
                    energy
                    instruments(age != nil, now: now)
                }.frame(height: max(178, min(285, size.height * 0.34)))
            }
            if tireAlerts.isEmpty {
                Text(input.bluetooth ? "蓝牙数据可能延迟，请以车机为准" : "行程采样有延迟，请以车机为准")
                    .font(.caption2).opacity(0.65)
            } else {
                Button { detailPanel = .tires } label: {
                    Label(tireAlerts + "胎压告警 · 查看四轮", systemImage: "exclamationmark.triangle.fill")
                        .font(.caption.bold()).foregroundStyle(.orange)
                }.buttonStyle(.plain)
            }
        }
        .padding(.horizontal, wide ? 14 : 12)
        .padding(.vertical, short ? 4 : 10)
        .frame(width: size.width, height: size.height)
    }

    @ViewBuilder
    private func instruments(_ fresh: Bool, now: Date) -> some View {
        switch detailPanel {
        case .route:
            journey(fresh)
        case .tires:
            card { TireGrid(wheels: input.tires, now: now, theme: theme) }
        case .power:
            let ms = Int64(now.timeIntervalSince1970 * 1000)
            card {
                PowerPlot(lines: history.segments(now: ms, bluetooth: input.bluetooth),
                          now: ms, theme: theme, bluetooth: input.bluetooth)
            }
        }
    }

    // Mirror only the readout. An unmirrored exit affordance stays on the phone.
    private func hud(_ age: Int?, size: CGSize) -> some View {
        let fresh = age != nil
        let scale = min(size.width * 0.39, size.height * 0.44)
        return Button { mirror = false } label: {
            VStack(spacing: 4) {
                Spacer(minLength: 0)
                VStack(spacing: 4) {
                    Text((input.bluetooth ? "蓝牙" : "TeslaMate") + " · " +
                         (age.map { "\($0) 秒前" } ?? (input.timestamp == nil ? input.status : "采样已过期")))
                        .foregroundStyle(fresh ? theme.accent : .orange)
                    Text(digits(fresh ? input.speed : nil, 0))
                        .font(.system(size: scale, weight: .bold, design: .rounded))
                    HStack(spacing: 18) {
                        if input.bluetooth { Text(fresh ? input.gear ?? "—" : "—").foregroundStyle(theme.accent) }
                        Text("km/h")
                        Label((input.battery.map(String.init) ?? "—") + "%", systemImage: "battery.75")
                    }.font(.title2.bold())
                    if !tireAlerts.isEmpty {
                        Label(tireAlerts + "胎压告警", systemImage: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                    }
                }.scaleEffect(x: -1, y: 1)
                Spacer(minLength: 0)
                Text("轻触任意位置退出 HUD").font(.caption).opacity(0.55)
            }
            .padding(10).frame(maxWidth: .infinity, maxHeight: .infinity)
            .contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityHint("轻触退出镜像")
    }

    private func updateIdleTimer() {
        guard keepAwake, phase == .active, !garage.locked else { restoreIdleTimer(); return }
        if priorIdleSetting == nil { priorIdleSetting = UIApplication.shared.isIdleTimerDisabled }
        UIApplication.shared.isIdleTimerDisabled = true
    }

    private func restoreIdleTimer() {
        if let priorIdleSetting { UIApplication.shared.isIdleTimerDisabled = priorIdleSetting }
        priorIdleSetting = nil
    }

    private func header(_ age: Int?, _ now: Date) -> some View {
        HStack(spacing: 4) {
            Circle().fill(age == nil ? Color.orange : theme.accent).frame(width: 8, height: 8)
            Text(input.bluetooth ? "蓝牙直连" : "TeslaMate").font(.subheadline.bold())
            Text(age.map { "\($0) 秒前" } ?? (input.timestamp == nil ? input.status : "采样已过期"))
                .foregroundStyle(age == nil ? Color.orange : theme.accent).font(.caption)
            Spacer(minLength: 2)
            Text(now, style: .time).font(.subheadline.bold())
            Menu {
                Picker("仪表主题", selection: $theme) {
                    ForEach(InstrumentTheme.allCases, id: \.self) { Text($0.rawValue).tag($0) }
                }.pickerStyle(.inline)
                Divider()
                Picker("信息面板", selection: $detailPanel) {
                    ForEach(InstrumentDetail.allCases, id: \.self) { Text($0.rawValue).tag($0) }
                }.pickerStyle(.inline)
                Divider()
                Button { mirror = true } label: {
                    Label("HUD 左右镜像", systemImage: "arrow.left.and.right.righttriangle.left.righttriangle.right")
                }
            } label: {
                Image(systemName: "slider.horizontal.3").frame(width: 44, height: 44)
            }.accessibilityLabel("主题、信息面板与 HUD")
            Button { keepAwake.toggle() } label: {
                Image(systemName: keepAwake ? "sun.max.fill" : "sun.max")
                    .foregroundStyle(keepAwake ? theme.accent : theme.text).frame(width: 44, height: 44)
            }.accessibilityLabel(keepAwake ? "关闭屏幕常亮" : "保持屏幕常亮")
            Button(action: close) {
                Image(systemName: "xmark.circle.fill").font(.title2).frame(width: 44, height: 44)
            }.accessibilityLabel("退出仪表盘")
        }.buttonStyle(.plain)
    }

    private func speedometer(_ fresh: Bool, height: CGFloat) -> some View {
        let power = fresh ? input.power : nil
        let regen = (power ?? 0) < 0
        return VStack(spacing: 3) {
            if input.bluetooth {
                HStack(spacing: 14) {
                    ForEach(["P", "R", "N", "D"], id: \.self) { gear in
                        let selected = fresh && gear == input.gear
                        Text(gear).font(.headline.bold()).frame(width: 30, height: 26)
                            .foregroundStyle(selected ? Color.ink : theme.text.opacity(0.55))
                            .background(selected ? theme.accent : .clear, in: RoundedRectangle(cornerRadius: 7))
                    }
                }
            } else {
                Text("行程采样速度").font(.callout.bold()).foregroundStyle(theme.text.opacity(0.7))
            }
            Spacer(minLength: 0)
            if theme == .sport {
                SportDial(speed: fresh ? input.speed : nil, tint: theme.accent)
                    .frame(maxHeight: 380)
            } else {
                Text(digits(fresh ? input.speed : nil, 0))
                    .font(.system(size: max(54, min(210, height * 0.53)), weight: .bold, design: .rounded))
                    .minimumScaleFactor(0.4).frame(maxWidth: .infinity)
                Text("km/h").font(.headline).foregroundStyle(theme.text.opacity(0.7))
            }
            Spacer(minLength: 0)
            HStack(spacing: 6) {
                Text(regen ? "回收" : (input.bluetooth ? "功率" : "区间功率"))
                Text(digits(power.map { abs($0) }, 0) + " kW").bold()
            }.font(.subheadline).foregroundStyle(regen ? theme.regen : theme.text)
            GeometryReader { bar in
                let middle = bar.size.width * 0.33
                let fraction = CGFloat(min(1, abs(power ?? 0) / (regen ? 100 : 300)))
                let length = fraction * (regen ? middle : bar.size.width - middle)
                ZStack(alignment: .leading) {
                    Capsule().fill(.white.opacity(0.13))
                    Capsule().fill(regen ? theme.regen : theme.drive)
                        .frame(width: length).offset(x: regen ? middle - length : middle)
                    Rectangle().fill(.white).frame(width: 2).offset(x: middle)
                }
            }.frame(height: 6).padding(.top, 4)
        }.padding(.horizontal, 6).frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private var energy: some View {
        let level = min(100, max(0, input.battery ?? 0))
        let color: Color = (input.battery ?? 100) <= 20 ? .orange : theme.accent
        return card {
            Label("剩余电量", systemImage: "battery.75").foregroundStyle(color)
            Text((input.battery.map(String.init) ?? "—") + "%").font(.system(size: 40, weight: .bold, design: .rounded))
            ProgressView(value: Double(level), total: 100).tint(color)
            Spacer(minLength: 4)
            Text("表显续航").foregroundStyle(.secondary)
            Text(digits(input.range, 0) + " km").font(.title2.bold())
        }
    }

    private func journey(_ fresh: Bool) -> some View {
        card {
            if fresh, let km = input.remaining, km >= 0 {
                Label("导航剩余", systemImage: "location.fill").foregroundStyle(theme.accent)
                Text(digits(km) + " km").font(.title.bold())
                Spacer(minLength: 4)
                detail("剩余时间", digits(input.minutes, 0) + " 分")
                detail("到达电量", digits(input.arrival, 0) + "%")
            } else {
                Label(input.trip == nil ? "累计里程" : "行程里程", systemImage: "road.lanes").foregroundStyle(theme.accent)
                Text(digits(input.trip ?? input.odometer, input.trip == nil ? 0 : 1) + " km").font(.title2.bold())
                Spacer(minLength: 4)
                detail("车内", digits(input.inside) + "°C")
                detail("车外", digits(input.outside) + "°C")
            }
        }
    }

    private func detail(_ label: String, _ value: String) -> some View {
        HStack(spacing: 4) {
            Text(label).foregroundStyle(.secondary)
            Spacer(minLength: 1)
            Text(value).bold()
        }
    }

    private func card<Content: View>(@ViewBuilder _ content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: 6, content: content)
            .font(.subheadline).padding(10)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
            .background(theme.text.opacity(0.055), in: RoundedRectangle(cornerRadius: 21))
            .overlay { RoundedRectangle(cornerRadius: 21).stroke(theme.text.opacity(0.10)) }
    }
}
