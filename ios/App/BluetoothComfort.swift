import SwiftUI

struct BluetoothComfort: View {
    let reading: BLEReading
    @Binding var pending: CarAction?
    @State private var limit = 80
    @State private var amps = 5
    @State private var time = Date()
    @State private var driver = 44
    @State private var passenger = 44
    @State private var seat = 0
    @State private var level = 1
    @State private var showCharge = false
    @State private var showClimate = false
    private let seats = ["前排左", "前排右", "二排左", "二排中", "二排右", "三排左", "三排右"]
    private let levels = ["关闭", "低", "中", "高"]
    private var maxAmps: Int { min(80, reading.MaxAmps ?? 0) }

    var body: some View {
        Panel {
            DisclosureGroup(isExpanded: $showCharge) {
                charging
            } label: {
                Label("充电管理", systemImage: "bolt.car.fill").font(.headline)
                Spacer()
                Text(reading.Charging).font(.caption)
            }
            HStack {
                Metric(label: "充电上限", value: reading.Limit.map(String.init) ?? "—", unit: "%")
                Metric(label: "设定电流", value: reading.Amps.map(String.init) ?? "—", unit: "A")
                Metric(label: "充电口", value: reading.Port.map { $0 ? "已开" : "已关" } ?? "—")
            }
        }
        Panel {
            DisclosureGroup(isExpanded: $showClimate) {
                climate
            } label: {
                Label("温控与座椅", systemImage: "fan.fill").font(.headline)
                Spacer()
                Text(reading.AC.map { $0 ? "空调已开" : "空调已关" } ?? "—").font(.caption)
            }
            Text("具体功能取决于车辆配置和固件。调节温度、座椅前请先开启空调。")
                .font(.caption).foregroundStyle(.secondary)
        }
    }

    private func pair(_ first: CarAction, _ second: CarAction) -> some View {
        HStack {
            Button { pending = first } label: { Text(first.title).frame(maxWidth: .infinity) }
            Button { pending = second } label: { Text(second.title).frame(maxWidth: .infinity) }
        }.buttonStyle(.bordered).font(.subheadline)
    }

    private var charging: some View {
        VStack(alignment: .leading, spacing: 14) {
            pair(CarAction("charge", "开始充电"), CarAction("stopCharge", "停止充电"))
            pair(CarAction("port", "打开充电口"), CarAction("closePort", "关闭充电口"))
            Divider()
            Stepper("目标电量  \(limit)%", value: $limit, in: 50...100)
            Button("设置充电上限") { pending = CarAction("limit", "设置上限为 \(limit)%", limit) }
            if maxAmps >= 5 {
                Stepper("充电电流  \(amps) A", value: $amps, in: 5...maxAmps)
                Button("设置充电电流") { pending = CarAction("amps", "设置电流为 \(amps) A", amps) }
                    .disabled(amps > maxAmps)
            } else {
                Text("车辆未提供可用电流上限").foregroundStyle(.secondary)
            }
            Divider()
            DatePicker("预约开始", selection: $time, displayedComponents: .hourAndMinute)
            Text("按车辆所在地时间设置，可能替换原有预约。").foregroundStyle(.secondary).font(.caption)
            let hour = Calendar.current.component(.hour, from: time)
            let minute = Calendar.current.component(.minute, from: time)
            let label = String(format: "%02d:%02d", hour, minute)
            pair(CarAction("schedule", "预约 \(label)", hour * 60 + minute), CarAction("cancelSchedule", "取消预约"))
        }.font(.subheadline).padding(.top, 12)
        .onAppear {
            limit = min(100, max(50, reading.Limit ?? 80))
            amps = max(5, min(maxAmps, reading.Amps ?? 5))
        }
        .onChange(of: maxAmps) { _, value in amps = max(5, min(amps, value)) }
    }

    private func temp(_ n: Int) -> String { String(format: "%.1f°C", Double(n) / 2) }

    private var climate: some View {
        VStack(alignment: .leading, spacing: 14) {
            Stepper("主驾  " + temp(driver), value: $driver, in: 30...56)
            Stepper("副驾  " + temp(passenger), value: $passenger, in: 30...56)
            Button("应用双区温度") {
                pending = CarAction("temp", "主驾 \(temp(driver)) · 副驾 \(temp(passenger))", driver, passenger)
            }
            Divider()
            HStack {
                Text("座椅位置")
                Spacer()
                Picker("位置", selection: $seat) {
                    ForEach(seats.indices, id: \.self) { i in Text(seats[i]).tag(i) }
                }.labelsHidden()
            }
            Picker("强度", selection: $level) {
                ForEach(levels.indices, id: \.self) { i in Text(levels[i]).tag(i) }
            }.pickerStyle(.segmented)
            HStack {
                Button("座椅加热") { pending = CarAction("heat", seats[seat] + "加热 · " + levels[level], seat, level) }
                Button("座椅通风") { pending = CarAction("vent", seats[seat] + "通风 · " + levels[level], seat, level) }
                    .disabled(seat >= 2)
            }.buttonStyle(.bordered)
            Divider()
            pair(CarAction("wheelOn", "方向盘加热"), CarAction("wheelOff", "关闭加热"))
            pair(CarAction("defrost", "强力除霜"), CarAction("stopDefrost", "关闭除霜"))
        }.font(.subheadline).padding(.top, 12)
    }
}
