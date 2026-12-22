import SwiftUI

struct Insights: View {
    @EnvironmentObject var garage: Garage
    @State var search=""
    private var favorites:Set<String> {garage.local("favorites",Set<String>())}
    private let groups = [
        ("行程", ["最近行程","实时行程","查行程","查历史","查本轮","查旅程","查用车分析","查对比","查通勤","查排行榜"]),
        ("电池与充电", ["查电池健康","查电池","查续航","查能耗","查充电","查充电记录","最近充电","本月电费","查本年电费"]),
        ("停车与哨兵", ["查停车","查哨兵","查耗电峰值","查上周足迹"]),
        ("用车报告", ["今日总结","昨日总结","本周总结","本月总结","年度总结"])
    ]
    var body: some View {
        AdaptiveList {
            if search.isEmpty && garage.enabled("recordsMobile") && garage.selected>0 {
                Section { RecordsPanel().listRowInsets(EdgeInsets()).listRowBackground(Color.clear) }
            }
            if !favorites.isEmpty && search.isEmpty {
                Section("常用") {ForEach(favorites.sorted(),id:\.self){name in NavigationLink(name){QueryView(name:name)}}}
            }
            if garage.enabled("batteryLab") && garage.enabled("batteryCharts") {
                NavigationLink { BatteryCenter() } label: { MenuLine(title:"电池健康中心",icon:"battery.100.bolt",color:.green) }
            }
            Section("数据中心") {
                ForEach(Analysis.allCases.filter{search.isEmpty || $0.title.contains(search)}, id: \.self) { view in
                    NavigationLink { AnalysisScreen(view: view) } label: {
                        MenuLine(title: view.title, icon: view.icon)
                    }.disabled(!garage.enabled(view.rawValue))
                }
                NavigationLink { Footprints() } label: {
                    MenuLine(title: "足迹地图与轨迹导出", icon: "map.fill", color: .blue)
                }
            }
        } trailing: {
            ForEach(groups.indices, id: \.self) { i in
                Section(groups[i].0) {
                    ForEach(groups[i].1.filter{search.isEmpty || $0.contains(search)}, id: \.self) { name in
                        NavigationLink(name.hasPrefix("查") ? String(name.dropFirst()):name) { QueryView(name: name) }
                            .swipeActions {Button(favorites.contains(name) ? "移除":"收藏") {garage.store("favorites",favorites.symmetricDifference([name]))}.tint(.orange)}
                    }
                }
            }
        }.navigationTitle("数据").searchable(text:$search,prompt:"查找用车功能 · 左滑收藏").toolbar { CarPicker() }
    }
}

enum Analysis: String, CaseIterable {
    case calendar, batteryCharts, energyCharts, parkingTimeline
    var title: String {
        switch self {
        case .calendar: return "行程日历"
        case .batteryCharts: return "电池趋势"
        case .energyCharts: return "能耗分析"
        case .parkingTimeline: return "停车时间轴"
        }
    }
    var icon: String {
        switch self {
        case .calendar: return "calendar"
        case .batteryCharts: return "battery.75percent"
        case .energyCharts: return "waveform.path.ecg"
        case .parkingTimeline: return "parkingsign.circle.fill"
        }
    }
}

struct AnalysisScreen: View {
    let view: Analysis
    @EnvironmentObject var garage: Garage
    @State private var refresh = 0
    var body: some View {
        ScrollView {
            VStack(spacing: 16) {
                PeriodBar()
                if garage.selected == 0 { EmptyState(text: "请先选择车辆") }
                else if garage.period.valid {
                    let range = garage.period
                    let params = range.query(garage.selected).merging(["view":view.rawValue]) { _, v in v }
                    Remote(key: "\(garage.selected)-\(range.from)-\(range.to)-\(refresh)") { client -> Dashboard in
                        try await client.read("dashboard", params)
                    } content: { data in
                        if !data.db && view != .parkingTimeline { EmptyState(text: "尚未配置 TeslaMate 数据库") }
                        else { results(data) }
                    }
                }
            }.padding().frame(maxWidth: 700).frame(maxWidth: .infinity)
        }.background(Color.paper.ignoresSafeArea())
            .navigationTitle(view.title).navigationBarTitleDisplayMode(.inline)
            .toolbar { CarPicker() }.refreshable { refresh += 1 }
    }

    @ViewBuilder private func results(_ data: Dashboard) -> some View {
        switch view {
        case .calendar:
            let days = data.days
            Panel {
                HStack {
                    Metric(label: "行驶里程", value: digits(days.reduce(0) { $0 + $1.KM }), unit: "km")
                    Metric(label: "驾驶时间", value: digits(days.reduce(0) { $0 + $1.Minutes } / 60), unit: "h")
                    Metric(label: "行程", value: String(days.reduce(0) { $0 + $1.Drives }), unit: "段")
                }
            }
            TripCalendar(days: days)
            if garage.enabled("csv") {
                CSVShare(title: "行程日历", rows: [["日期","行程","里程 km","耗电 kWh","驾驶分钟"]] + days.map {
                    [$0.Day, String($0.Drives), digits($0.KM, 2), $0.Missing == 0 ? digits($0.KWh, 2) : "", digits($0.Minutes)]
                })
            }
        case .batteryCharts:
            if let health = data.battery {
                Panel {
                    HStack {
                        Metric(label: "累计充入", value: digits(health.Added), unit: "kWh")
                        Metric(label: "快充占比", value: health.Added > 0 ? digits(100 * health.Fast / health.Added) : "—", unit: "%")
                    }
                    Divider()
                    BatterySummary(data:data,added:health.Added)
                    SectionTitle(title: "估算可用容量", detail: "截至结束日 · 近 12 个月")
                    SeriesChart(numbers: health.Monthly, labels: data.months ?? [], unit: "kWh")
                }
            } else { EmptyState(text: "暂无容量样本") }
            if garage.enabled("csv"), let health = data.battery, let months = data.months {
                CSVShare(title: "电池容量", rows: [["月份","估算容量 kWh"]] + zip(months, health.Monthly).map { [$0.0, digits($0.1, 2)] })
            }
            NavigationLink("查看电池健康报告") { QueryView(name: "查电池健康") }
        case .energyCharts:
            Panel {
                SectionTitle(title: "每日行驶净耗电")
                SeriesChart(numbers: data.days.map { $0.Drives > 0 && $0.Missing == 0 ? $0.KWh : nil },
                            labels: data.days.map { String($0.Day.suffix(5)) }, unit: "kWh")
            }
            if let groups=data.byMonth,!groups.isEmpty {
                MonthlyPerformance(groups:groups)
            }
            let lines = [data.speed, data.temperature].compactMap { $0 } + (data.journeys ?? [])
            ForEach(lines.indices, id: \.self) { index in
                Panel { Text(lines[index]).font(.subheadline).lineSpacing(5) }
            }
        case .parkingTimeline:
            let sessions = data.parking ?? []
            Panel {
                HStack {
                    Metric(label: "哨兵期间掉电", value: String(data.days.reduce(0) { $0 + $1.Sentry }), unit: "%")
                    Metric(label: "待机期间掉电", value: String(data.days.reduce(0) { $0 + $1.Standby }), unit: "%")
                }
                if let kwh=Double(garage.profile.capacity), let rate=garage.car?.live?.electric,rate>0 {
                    let lost=Double(data.days.reduce(0){$0+$1.Sentry})*kwh/100
                    Text("按档案容量估算哨兵掉电约 "+digits(lost,2)+" kWh · ¥"+digits(lost*rate,2)).font(.caption)
                }
                Text("仅计实际观测，停车按结束时间归档。").font(.caption).foregroundStyle(.secondary)
            }
            if garage.enabled("csv") && !sessions.isEmpty {
                CSVShare(title: "停车时间轴", rows: [["开始","结束","停车分钟","哨兵分钟","掉电 %"]] + sessions.map {
                    [$0.Start, $0.End, String($0.Minutes), String($0.On), $0.Loss.map { String($0) } ?? ""]
                })
            }
            if sessions.isEmpty { EmptyState() }
            LazyVStack {
                ForEach(sessions.indices.reversed(), id: \.self) { index in
                    let s = sessions[index]
                    Panel {
                        Text("\(s.Start.timestamp) → \(s.End.timestamp)").font(.subheadline)
                        HStack {
                            Metric(label: "停车", value: String(s.Minutes), unit: "min")
                            Metric(label: "哨兵", value: String(s.On), unit: "min")
                            Metric(label: "掉电", value: s.Loss.map { String($0) } ?? "—", unit: "%")
                        }
                    }
                }
            }
            if let drains = data.drains, !drains.isEmpty {
                Panel {
                    SectionTitle(title: "掉电记录")
                    ForEach(Array(drains.sorted { $0.At > $1.At }.enumerated()), id: \.offset) { _, row in
                        LabeledContent("\(row.At)  \(row.Kind)", value: "\(row.Loss)%")
                    }
                }
            }
        }
    }
}

struct TripCalendar: View {
    let days: [DaySummary]
    var offset: Int {
        guard let day = days.first, let date = Period.formatter().date(from: day.Day) else { return 0 }
        return (Calendar(identifier: .gregorian).component(.weekday, from: date) + 5) % 7
    }
    var body: some View {
        Panel {
            SectionTitle(title: "每日里程", detail: "点选日期查看行程")
            LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 4), count: 7), spacing: 7) {
                ForEach(Array("一二三四五六日"), id: \.self) { day in Text(String(day)).font(.caption) }
                ForEach(0..<offset, id: \.self) { _ in Color.clear.frame(height: 1) }
                ForEach(days) { day in
                    NavigationLink { QueryView(name: "查行程", day: day.Day) } label: {
                        VStack(spacing: 4) {
                            Text(String(day.Day.suffix(5))).font(.system(size: 10, weight: .medium))
                            Text(day.Drives == 0 ? "·" : digits(day.KM, 1)).font(.caption2.bold())
                        }.monospacedDigit().lineLimit(1).minimumScaleFactor(0.5)
                            .frame(maxWidth: .infinity, minHeight: 48)
                            .background(Color.forest.opacity(day.Drives == 0 ? 0.035 : min(0.6,0.12+day.KM/200)), in: RoundedRectangle(cornerRadius: 9))
                    }.disabled(day.Drives == 0)
                }
            }
            Text("单位 km · 按出发日归档已结束的行程").font(.caption).foregroundStyle(.secondary)
        }
    }
}
