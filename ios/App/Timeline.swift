import SwiftUI

struct SentryHalo: View {
    @Environment(\.accessibilityReduceMotion) var reduced
    @State private var pulse = false
    var body: some View {
        Ellipse().stroke(Color.glow.opacity(0.5),lineWidth: 2)
            .scaleEffect(pulse ? 0.98 : 0.76).opacity(pulse ? 0.15 : 0.8)
            .onAppear {
                if !reduced { withAnimation(.easeInOut(duration: 2.4).repeatForever()) { pulse = true } }
            }.accessibilityHidden(true)
    }
}

extension Garage {
    func realRange(_ level: Int) -> Double? {
        let valid = week.filter { ($0.KM ?? 0)>0 && $0.Energy != nil }
        let energy = valid.compactMap(\.Energy).reduce(0,+)
        let km = valid.compactMap(\.KM).reduce(0,+)
        let capacity = Double(profile.capacity) ?? local("usable",0.0)
        guard km >= 30, energy > 0, capacity > 0, capacity.isFinite else { return nil }
        return Double(level) / 100 * capacity * km / energy
    }
}

struct QuickActions: View {
    static let order = "行程,定位,充电,胎压,记账"
    let names: String
    private let icons = ["行程":"point.topleft.down.to.point.bottomright.curvepath","定位":"location.fill","胎压":"gauge.with.dots.needle.33percent","充电":"bolt.fill","记账":"plus"]
    var body: some View {
        HStack(spacing:4) {
            ForEach(names.components(separatedBy:","),id:\.self) { name in
                Shortcut(name:name, icon:icons[name] ?? "car", command:"查车况")
            }
        }.padding(.vertical,4)
    }
}

struct TodayDrive: View {
    @EnvironmentObject var garage:Garage
    @State private var page: JourneyPage?
    private var query: [String:String] {
        var p = Period.quick("本月",today:garage.today)
        p.start = Calendar.current.date(byAdding:.day,value:-29,to:p.end) ?? p.start
        return p.query(garage.selected).merging(["latest":"1","quick":"1"]){ $1 }
    }
    private var loadKey: String {
        let state = garage.car?.state ?? ""
        let privacy = garage.enabled("privacy")
        let maps = garage.enabled("maps")
        return "\(garage.scope)|\(garage.today)|\(state)|\(privacy)|\(maps)|\(garage.revision)"
    }

    @MainActor private func fetch() async {
        guard let client = garage.client else {return}
        var params = query
        do {
            let first: JourneyPage = try await client.read("journal", params)
            guard first.days != nil, !Task.isCancelled else {return}
            page = first
            if first.needsLookup {
                params.removeValue(forKey:"quick")
                let updated: JourneyPage = try await client.read("journal", params)
                if !Task.isCancelled {page = updated}
            }
        } catch { /* The journal remains accessible if this optional preview fails. */ }
    }

    private func metrics(_ day: DaySummary?) -> some View {
        let energy: Double? = (day?.Missing ?? 0) > 0 ? nil : (day?.KWh ?? 0)
        let price: Double = garage.car?.live?.electric ?? 0
        let cost: Double? = price > 0 ? energy.map { $0 * price } : nil
        return HStack {
            Metric(label:"里程",value:digits(day?.KM ?? 0),unit:"km")
            Metric(label:"净耗电",value:digits(energy,2),unit:"kWh")
            Metric(label:"估算电费",value:digits(cost,2),unit:"元")
        }
    }

    private func latest(_ last: Journey) -> some View {
        let params = query.filter { $0.key != "quick" }
        return NavigationLink {
            JourneyDetail(trip:last,params:params)
        } label:{
            VStack(alignment:.leading,spacing:8) {
                SectionTitle(title:"最近行程",detail:last.Start+"  ›")
                Text(garage.enabled("privacy") ? "已隐藏地点" : last.title).font(.subheadline.bold()).lineLimit(2)
                if let points=last.Points, points.count>1 {
                    RoutePreview(points:points,cursor:points.count-1)
                        .frame(height:120).clipShape(RoundedRectangle(cornerRadius:15)).allowsHitTesting(false)
                }
            }
        }.buttonStyle(.plain)
    }

    var body: some View {
        Group {
            if let page {
                let day = page.days?[garage.today]
                Panel {
                    SectionTitle(title:"今日用车", detail:"\(day?.Drives ?? 0) 段 · 已结束")
                    metrics(day)
                    if let last=page.rows.first {
                        Divider()
                        latest(last)
                    }
                }
            } else { Color.clear.frame(height:1) }
        }.task(id:loadKey) {
            page=nil
            await fetch()
        }
    }
}

extension JourneyPage {
    var needsLookup: Bool { deferred == true && rows.contains{$0.From.isEmpty || $0.To.isEmpty} }
}

struct TripBook:Codable {
    var notes:[Int:String] = [:]
    var aliases:[String:String] = [:]
    var groups:[String:[Int]] = [:]
    func label(_ value:String) -> String {
        guard let name=aliases[value], !name.isEmpty else{return value}
        return name+" · "+value
    }
}

struct DriveFeed: View {
    @EnvironmentObject var garage:Garage
    let params:[String:String]
    @State private var rows:[Journey]=[]
    @State private var days:[String:DaySummary]=[:]
    @State private var next=0
    @State private var more=true
    @State private var failure:String?
    @State private var busy=false
    @State private var picks=Set<Int>()
    @State private var groupName=""
    @State private var naming=false
    @State private var activeGroup:String?
    @State private var retry=0
    private var book:TripBook { garage.local("book",TripBook()) }
    private var stars:Set<Int>{garage.local("stars",[])}
    private var shown:[Journey] {
        guard let name=activeGroup,let ids=book.groups[name] else{return rows}
        return rows.filter{ids.contains($0.ID)}
    }

    private func load() async {
        guard !busy,more,let client=garage.client else{return}
        busy=true
        defer {busy=false}
        var q=params
        q["page"]=String(next)
        do {
            if next==0 {try await Task.sleep(for:.milliseconds(240))}
            let result:JourneyPage = try await client.read("journal",q.merging(["quick":"1"]){$1})
            try Task.checkCancellation()
            let existing=Set(rows.map(\.ID))
            rows += result.rows.filter{!existing.contains($0.ID)}
            days=result.days ?? [:]
            more = next*8 < result.total && !result.rows.isEmpty
            if result.needsLookup, let enriched:JourneyPage = try? await client.read("journal",q),!Task.isCancelled {
                for row in enriched.rows {
                    if let i=rows.firstIndex(where:{$0.ID==row.ID}) {rows[i]=row}
                }
            }
            next += 1
        } catch { if !Task.isCancelled { failure=error.localizedDescription } }
    }

    private func header(_ date:String) -> some View {
        let yesterday=Period.quick("昨天",today:garage.today).from
        let label=date==garage.today ? "今天" : date==yesterday ? "昨天" : date
        return HStack {
            Text(label).font(.headline)
            Spacer()
            if let d=days[date],activeGroup==nil {
                Text("\(d.Drives) 段 · \(digits(d.KM)) km · \(digits(d.Minutes,0)) 分钟").font(.caption).foregroundStyle(.secondary)
            }
        }.padding(.top,6)
    }

    private func card(_ trip:Journey) -> some View {
        NavigationLink {
            JourneyDetail(trip:trip,params:garage.period.query(garage.selected))
        } label:{
            JourneyCard(trip:trip,starred:stars.contains(trip.ID))
                .overlay(alignment:.topLeading) {
                    if picks.contains(trip.ID) {Image(systemName:"checkmark.circle.fill").foregroundStyle(.teal).background(.white,in:Circle())}
                }
        }.buttonStyle(.plain).contextMenu {
            Button(stars.contains(trip.ID) ? "取消收藏":"收藏",systemImage:"star"){
                garage.store("stars",stars.symmetricDifference([trip.ID]))
            }
            Button(picks.contains(trip.ID) ? "取消选择":"选择合并",systemImage:"rectangle.stack"){
                picks.formSymmetricDifference([trip.ID])
            }
            ShareLink(item:"\(trip.Start) · \(digits(trip.KM,2)) km · \(digits(trip.Minutes,0)) 分钟")
        }
    }

    var body:some View {
        let list=shown
        LazyVStack(spacing:14) {
            if !book.groups.isEmpty {
                Menu(activeGroup ?? "已合并旅程") {
                    Button("全部"){activeGroup=nil}
                    ForEach(book.groups.keys.sorted(),id:\.self){name in
                        Button(name){activeGroup=name}
                    }
                }
            }
            if activeGroup != nil || !picks.isEmpty {
                let chosen=activeGroup != nil ? list : list.filter{picks.contains($0.ID)}
                Panel {
                    SectionTitle(title:"当前范围 · \(chosen.count) 段",detail:"\(digits(chosen.reduce(0){$0+$1.KM})) km")
                    Text("行驶 \(digits(chosen.reduce(0){$0+$1.Minutes},0)) 分钟 · 耗电 \(digits(chosen.allSatisfy{$0.Energy != nil} ? chosen.reduce(0){$0+($1.Energy ?? 0)} : nil,2)) kWh")
                    if garage.enabled("ledger"),!chosen.isEmpty {
                        NavigationLink("查看自驾账单"){ JourneyCosts(trips:chosen) }
                    }
                    if let name=activeGroup {
                        Button("解除合并",role:.destructive){var b=book;b.groups[name]=nil;garage.store("book",b);activeGroup=nil}
                    } else {
                        Button("命名并合并"){naming=true}.disabled(chosen.count<2)
                        Button("取消选择"){picks.removeAll()}
                    }
                }
            }
            ForEach(Array(list.enumerated()),id:\.element.ID) { i,row in
                let date=String(row.Start.prefix(10))
                if i==0 || !list[i-1].Start.hasPrefix(date) {header(date)}
                card(row)
            }
            if let failure {
                Button(failure+" · 重试"){self.failure=nil;retry+=1}
            } else if more || busy {
                ProgressView().padding().id(next)
                    .onAppear { if !busy && next>0 && more {retry+=1} }
            } else if list.isEmpty { EmptyState(text:"当前时间范围没有匹配行程") }
        }
        .sensoryFeedback(.selection,trigger:picks)
        .task(id:retry) { await load() }
        .alert("合并为旅程",isPresented:$naming){
            TextField("例如 · 周末自驾",text:$groupName)
            Button("取消",role:.cancel){}
            Button("保存"){
                var b=book;b.groups[groupName]=Array(picks);garage.store("book",b)
                activeGroup=groupName;picks.removeAll();groupName=""
            }.disabled(groupName.trimmingCharacters(in:.whitespaces).isEmpty || book.groups[groupName] != nil)
        }
    }
}

struct TripNotes: View {
    @EnvironmentObject var garage:Garage
    let trip: Journey
    @State private var note=""
    @State private var from=""
    @State private var to=""
    var body:some View {
        Panel {
            SectionTitle(title:"行程备注",detail:"长按列表卡片可合并")
            TextField("标签或出行目的",text:$note,axis:.vertical)
            if !garage.enabled("privacy") {
                if !trip.From.isEmpty {TextField("起点别名 · "+trip.From,text:$from)}
                if !trip.To.isEmpty && trip.To != trip.From {TextField("终点别名 · "+trip.To,text:$to)}
            }
            Button("保存备注和别名"){
                var b:TripBook=garage.local("book",TripBook())
                b.notes[trip.ID]=note.isEmpty ? nil:note
                if !garage.enabled("privacy") {
                    if !trip.From.isEmpty {b.aliases[trip.From]=from.isEmpty ? nil:from}
                    if !trip.To.isEmpty && trip.To != trip.From {b.aliases[trip.To]=to.isEmpty ? nil:to}
                }
                garage.store("book",b)
            }.buttonStyle(.bordered)
        }.onAppear {
            let b:TripBook=garage.local("book",TripBook())
            note=b.notes[trip.ID] ?? "";from=b.aliases[trip.From] ?? "";to=b.aliases[trip.To] ?? ""
        }
    }
}

struct RouteComparison:View {
    let trip:Journey
    let mean:Journey.Mean
    func line(_ label:String,_ now:Double?,_ average:Double?) -> some View {
        GridRow {
            Text(label)
            Text(digits(now,2))
            Text(digits(average,2))
            if let now,let average {
                Text((now>average ? "+":"")+digits(now-average,2)).foregroundStyle(Color.forest)
            } else {Text("—")}
        }
    }
    var body:some View {
        Panel {
            SectionTitle(title:"同向路线",detail:"此前 \(mean.Count) 次")
            Grid(alignment:.trailing,horizontalSpacing:12,verticalSpacing:10){
                GridRow { Text("指标");Text("本次");Text("均值");Text("差值") }.foregroundStyle(.secondary)
                line("时长 min",trip.Minutes,mean.Minutes)
                line("耗电 kWh",trip.Energy,mean.Energy)
                line("Wh/km",trip.efficiency,mean.Efficiency)
                line("均速 km/h",trip.Minutes>0 ? trip.KM*60/trip.Minutes:nil,mean.Speed)
                line("达成率 %",trip.Achievement,mean.Achievement)
            }.font(.caption.monospacedDigit()).minimumScaleFactor(0.7)
        }
    }
}
