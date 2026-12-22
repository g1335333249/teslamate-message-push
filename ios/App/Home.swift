import SwiftUI
import Charts

struct MainTabs: View {
    @EnvironmentObject var garage: Garage
    @ObservedObject private var bridge = Bridge.shared
    @AppStorage("tab") private var tab = 0
    var body: some View {
        TabView(selection: $tab) {
            NavigationStack { Home() }
                .tabItem { Label("车库", systemImage: "car.side.fill") }.tag(0)
            NavigationStack { Journal() }.tabItem { Label("行程", systemImage:"map.fill") }.tag(4)
            NavigationStack { Insights() }
                .tabItem { Label("数据", systemImage: "chart.xyaxis.line") }.tag(1)
            NavigationStack { Ledger() }
                .tabItem { Label("账本", systemImage: "wallet.pass.fill") }.tag(2)
            NavigationStack { Management() }
                .tabItem { Label("我的", systemImage: "person.crop.circle.fill") }.tag(3)
        }
        .onChange(of:bridge.event?.id,initial:true){_,_ in
            if let event=bridge.event,garage.overview?.cars.contains(where:{$0.id==event.car})==true {garage.select(event.car)}
        }
        .sheet(item:$bridge.event){event in EventDestination(event:event)}
    }
}

struct Home: View {
    @EnvironmentObject var garage: Garage
    @AppStorage("panels") var order = "车况,趋势,总结"
    @AppStorage("hiddenPanels") var hidden = ""
    @AppStorage("quickOrder") private var shortcuts = QuickActions.order
    @State private var instruments = false
    private var online: Bool { garage.overview?.connected == true && garage.notice == nil }
    var body: some View {
        AdaptivePage {
            HStack {
                VStack(alignment: .leading, spacing: 4) {
                    Text("行迹").font(.largeTitle.bold())
                    Text("TESLAMATE").tracking(2.5).font(.caption2.bold()).foregroundStyle(.secondary)
                }
                Spacer()
                CarPicker()
            }
            if let message = garage.notice {
                Label(message, systemImage: "wifi.exclamationmark").font(.footnote).foregroundStyle(.orange)
            }
            if let car = garage.car {
                if let live=car.live {
                    Cockpit(car:car,live:live).id(String(car.id)+car.state)
                } else { DashboardHero(car: car, connected: online) }
            }
        } trailing: {
            if let car = garage.car {
                instrumentButton
                BluetoothEntry(name: car.name, scope: garage.scope)
                let plans:[CarePlan]=garage.local("care",[])
                ForEach(plans.filter{!$0.done && $0.due(car.km)}) {plan in
                    NavigationLink {VehicleCare()} label:{
                        Label(plan.name+"已到期 · 查看养护计划",systemImage:"clock.badge.exclamationmark").foregroundStyle(.orange)
                    }
                }
                QuickActions(names: shortcuts)
                if garage.enabled("mobile") { TodayDrive() }
                ForEach(order.components(separatedBy:","),id:\.self) { item in
                if !hidden.contains(item) {
                if item=="车况" {
                Panel {
                    HStack {
                        Metric(label: "累计里程", value: digits(car.km, 0), unit: "km")
                        Metric(label: "车内温度", value: digits(car.inside), unit: "°C")
                        Metric(label: "室外温度", value: digits(car.outside), unit: "°C")
                    }
                    Divider()
                    NavigationLink { QueryView(name: "查车况") } label: {
                        HStack {
                            Label("完整车况", systemImage: "car.side")
                            Spacer()
                            Text(car.batteryAt?.timestamp ?? "等待上报").font(.caption).foregroundStyle(.secondary)
                            Image(systemName: "chevron.right").font(.caption)
                        }
                    }
                }
                } else if item=="趋势" { WeekPanel(days:garage.week) } else {
                Panel {
                    SectionTitle(title: "用车总结")
                    HStack {
                        ForEach(["今日总结","本周总结","本月总结","年度总结"], id: \.self) { name in
                            NavigationLink { QueryView(name: name) } label: {
                                Text(String(name.prefix(2))).frame(maxWidth: .infinity)
                            }.buttonStyle(.bordered)
                        }
                    }
                }
                } } }
            } else {
                EmptyState(text: "暂无车辆，等待 MQTT 上报")
            }
        }
        .background(Color.paper.ignoresSafeArea())
        .toolbar(.hidden, for: .navigationBar)
        .refreshable { await garage.refresh(force: true) }
        .fullScreenCover(isPresented: $instruments) { GarageInstruments().privacyShield() }
    }

    private var instrumentButton: some View {
        Button { instruments = true } label: {
            HStack(spacing: 12) {
                Image(systemName: "gauge.with.dots.needle.67percent")
                    .font(.title2).foregroundStyle(Color.glow).frame(width: 42, height: 42)
                VStack(alignment: .leading, spacing: 4) {
                    Text("车内仪表盘").font(.headline)
                    Text("TeslaMate · 行程采样").font(.caption).foregroundStyle(.white.opacity(0.75))
                }
                Spacer()
                Image(systemName: "arrow.up.left.and.arrow.down.right")
            }
            .foregroundStyle(.white).padding(14)
            .background { ZStack { Color.ink; Contours() } }
            .clipShape(RoundedRectangle(cornerRadius: 21))
        }.buttonStyle(.plain)
    }
}

struct Shortcut: View {
    let name, icon, command: String
    var body: some View {
        NavigationLink {
            switch name {
            case "行程": Journal()
            case "胎压": VehicleCare()
            case "定位": ParkingDesk()
            case "充电": Ledger(initial: 1)
            case "记账": Ledger(initial: 0, add: true)
            default: QueryView(name:command)
            }
        } label: {
            VStack(spacing: 9) {
                Image(systemName: icon).font(.title3.weight(.medium)).frame(width: 49, height: 49)
                    .background(Color.panel, in: Circle())
                Text(name).font(.subheadline).foregroundStyle(.primary)
            }.frame(maxWidth: .infinity)
        }
    }
}

struct DashboardHero: View {
    let car: Vehicle
    let connected: Bool
    private var tint: Color { (car.battery ?? 100) < 20 ? .orange : .glow }
    private var ratio: CGFloat { min(1, max(0, CGFloat(car.battery ?? 0) / 100)) }
    var body: some View {
        VStack(spacing: 12) {
            HStack {
                Circle().fill(connected && !car.offline ? tint : .orange).frame(width: 7,height: 7)
                Text(connected ? car.status : "采集断开 · 历史读数").font(.subheadline.weight(.medium))
                Spacer()
                NavigationLink { QueryView(name: "实时行程") } label: {
                    Label(car.state == "driving" ? "\(digits(car.speed, 0)) km/h" : "实时行程", systemImage: "location.north.fill")
                        .font(.caption.bold()).padding(.horizontal, 12).padding(.vertical, 8)
                        .background(.white.opacity(0.13), in: Capsule())
                }
            }
            ZStack {
                Circle().trim(from: 0, to: 0.72).stroke(.white.opacity(0.12), style: StrokeStyle(lineWidth: 13, lineCap: .round))
                Circle().trim(from: 0, to: 0.72 * ratio)
                    .stroke(LinearGradient(colors: [tint, tint.opacity(0.52)], startPoint: .topTrailing, endPoint: .bottomLeading),
                            style: StrokeStyle(lineWidth: 13, lineCap: .round))
                    .shadow(color: tint.opacity(0.25), radius: 8)
                Circle().inset(by: 17).trim(from: 0, to: 0.72)
                    .stroke(.white.opacity(0.35), style: StrokeStyle(lineWidth: 5, dash: [1, 8]))
            }
            .rotationEffect(.degrees(140.4)).frame(width: 206, height: 206)
            .overlay {
                VStack(spacing: 3) {
                    Image(systemName: car.state == "charging" ? "bolt.fill" : "car.side.fill")
                        .font(.title2).foregroundStyle(tint)
                    HStack(alignment: .firstTextBaseline, spacing: 2) {
                        Text(car.battery.map { String($0) } ?? "—")
                            .font(.system(size: 58, weight: .semibold, design: .rounded))
                            .contentTransition(.numericText())
                        Text("%").font(.title3)
                    }
                    Text("\(digits(car.range, 0)) km").font(.system(.title3, design: .rounded, weight: .medium))
                    Text("表显续航").font(.caption).foregroundStyle(.white.opacity(0.65))
                }.monospacedDigit()
            }.padding(.bottom, -12)
            HStack {
                Label(car.locked.map { $0 ? "车已上锁" : "车辆未锁" } ?? "车锁未知",
                      systemImage: car.locked == false ? "lock.open" : "lock")
                Spacer()
                Label(car.sentry.map { $0 ? "哨兵已开启" : "哨兵已关闭" } ?? "哨兵未知",
                      systemImage: "shield.lefthalf.filled")
            }.font(.subheadline.weight(.medium))
        }
        .foregroundStyle(.white).tint(.white).padding(20)
        .background(Contours())
        .background(RadialGradient(colors: [Color(red: 0.04, green: 0.33, blue: 0.34), .ink],
                                   center: .topTrailing, startRadius: 0, endRadius: 370))
        .clipShape(RoundedRectangle(cornerRadius: 30))
        .shadow(color: Color.ink.opacity(0.16), radius: 12, y: 6)
    }
}

struct WeekPanel: View {
    let days: [WeekDay]
    @State private var metric = 0
    private var values: [Double?] {
        days.map { metric == 0 ? $0.KM : metric == 1 ? $0.Energy : Double($0.Sentry) }
    }
    var body: some View {
        Panel {
            let total = values.compactMap { $0 }.reduce(0, +)
            let unit = ["km", "kWh", "%"][metric]
            let available = values.contains { $0 != nil }
            SectionTitle(title: "最近 7 天", detail: available ? "\(digits(total, metric == 2 ? 0 : 1)) \(unit)" : "")
            Picker("指标", selection: $metric) {
                Text("里程").tag(0); Text("净耗电").tag(1); Text("哨兵掉电").tag(2)
            }.pickerStyle(.segmented)
            if available {
                Chart {
                    ForEach(days.indices, id: \.self) { i in
                        BarMark(x: .value("日期", days[i].Day), y: .value(unit, values[i] ?? 0))
                            .foregroundStyle(i == days.count - 1 ? Color.forest : Color.forest.opacity(0.35))
                            .cornerRadius(5)
                    }
                }.frame(height: 135)
                Text(metric == 2 ? "仅统计观测到的哨兵开启时段" : "已结束行程 · 无读数的日期不计入合计")
                    .font(.caption).foregroundStyle(.secondary)
            } else { Text("等待可用数据").font(.footnote).foregroundStyle(.secondary) }
        }
    }
}
