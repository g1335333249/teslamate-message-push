import SwiftUI
import Charts
import MapKit

struct LiveState: Codable {
    let sensors: [String:Bool]?
    let issues: [String]?
    let tires: [Double?]?
    let tireTimes: [Int64?]?
    let tireWarnings: [Bool]?
    let powerHistory: [PowerSample]?
    let power, amps, volts, added, electric, distance, energy, lostKM: Double?
    let target, loss: Int?
    let tiresAt, finish, since, place, fixAt, destination: String?
    let remaining, minutes, arrival: Double?
    let fix: [Double]?
    let path: [Sample]?
}

extension String {
    var instant: Date? {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f.date(from: self) ?? ISO8601DateFormatter().date(from: self)
    }
}

struct RoutePlan:Decodable {
    struct Target:Decodable {let point:[Double]}
    let name:String?
    let destination:Target?
    let path:[[Double]]?
}

struct Cockpit: View {
    let car: Vehicle
    let live: LiveState
    @EnvironmentObject var garage: Garage
    @Environment(\.accessibilityReduceMotion) var reduce
    @Environment(\.scenePhase) private var phase
    @State private var plan:RoutePlan?
    @State private var powers = [Double]()
    private var charging: Bool { car.state == "charging" }
    private var driving: Bool { car.state == "driving" }
    private var profile: VehicleProfile { garage.profile }
    private var tint: Color { (car.battery ?? 100) < 20 ? .orange : .glow }
    var body: some View {
        VStack(alignment:.leading,spacing:16) {
            HStack {
                Label(garage.overview?.connected == true && garage.notice == nil ? car.status : "采集断开 · 历史读数",systemImage: "circle.fill")
                    .font(.caption.bold()).foregroundStyle(car.offline || garage.notice != nil ? Color.orange : tint)
                Spacer()
                if let at = car.batteryAt?.instant, at.timeIntervalSince1970 > 0 {
                    Text("电量更新 \(Text(at,style:.relative))前").font(.caption2)
                }
            }
            HStack(alignment:.firstTextBaseline) {
                Text(car.battery.map(String.init) ?? "—").font(.system(size:49,weight:.semibold,design:.rounded))
                    .contentTransition(.numericText()).animation(reduce ? nil : .snappy,value:car.battery)
                Text("%").foregroundStyle(tint)
                Spacer()
                Text(digits(car.range,0)).font(.system(.title,design:.rounded,weight:.medium))
                Text("km").foregroundStyle(.secondary)
            }.monospacedDigit()
            GeometryReader { frame in
                Capsule().fill(.white.opacity(0.14)).overlay(alignment: .leading) {
                    Capsule().fill(LinearGradient(colors: [tint.opacity(0.55), tint], startPoint: .leading, endPoint: .trailing))
                        .frame(width: frame.size.width * CGFloat(min(100,max(0,car.battery ?? 0))) / 100)
                }
            }.frame(height: 7)
            if let battery = car.battery, let predicted = garage.realRange(battery) {
                Text("按近 7 天能耗估算可行驶约 \(digits(predicted,0)) km").font(.caption)
            }
            if charging { chargingPanel }
            else if driving { drivingPanel }
            else {
                VehicleArtwork(finish: profile.finish).equatable()
                    .background { if car.sentry == true { SentryHalo() } }
                HStack {
                    Label(live.place?.isEmpty == false ? live.place! : "停车详情",systemImage:"parkingsign.circle.fill")
                    Spacer()
                    if let start = live.since?.instant { Text(start,style:.timer).monospacedDigit() }
                }
                if let loss = live.loss {
                    Text("停车掉电 \(loss)%  ·  续航减少 \(digits(live.lostKM)) km").font(.caption)
                }
            }
            if let issue = live.issues?.first ?? (car.locked == false && !driving ? "车辆未锁，请确认" : nil) {
                Label(issue, systemImage: "exclamationmark.triangle.fill").font(.subheadline.bold()).foregroundStyle(.orange)
            }
            HStack {
                if let at = live.fixAt?.instant { Text("定位 \(Text(at,style:.relative))前") }
                Spacer()
                if let at = live.tiresAt?.instant { Text("胎压 \(Text(at,style:.relative))前") }
            }.font(.caption2).opacity(0.8)
            Divider().overlay(.white.opacity(0.18))
            HStack {
                Label(car.locked.map { $0 ? "已锁车" : "未锁车" } ?? "锁未知",systemImage:car.locked == true ? "lock.fill":"lock.open")
                Spacer()
                Label(car.sentry.map { $0 ? "哨兵开启":"哨兵关闭" } ?? "哨兵未知",systemImage:"shield")
                Spacer()
                NavigationLink { VehicleCare() } label: { Image(systemName:"chevron.right.circle.fill").font(.title2) }.accessibilityLabel("车辆详情")
            }.font(.subheadline.bold())
            if !driving {
                HStack {
                    ForEach(["doors_open","windows_open","trunk_open","frunk_open","is_climate_on"],id:\.self) { key in
                        let active = live.sensors?[key]
                        let name = ["doors_open":"车门","windows_open":"车窗","trunk_open":"尾厢","frunk_open":"前厢","is_climate_on":"空调"][key] ?? ""
                        Text(name + (active.map { $0 ? "开":"关" } ?? "—")).font(.caption2)
                            .foregroundStyle(active == true ? Color.orange : Color.white.opacity(0.8)).frame(maxWidth:.infinity)
                    }
                }
            }
        }.foregroundStyle(.white).tint(.white).padding(20)
            .background(Contours()).background(LinearGradient(colors:[.ink,Color(red:0.025,green:0.31,blue:0.32)],startPoint:.bottomLeading,endPoint:.topTrailing))
            .clipShape(RoundedRectangle(cornerRadius:28))
            .task(id:garage.overview?.now) {
                guard phase == .active,driving,live.destination != nil,let service=garage.client,garage.overview?.connected==true,!car.offline else {plan=nil;return}
                let result:RoutePlan? = try? await service.read("navigation",["car":String(car.id)])
                if !Task.isCancelled {plan=result}
            }
            .onChange(of:garage.overview?.now,initial:true) { _,_ in
                if charging,garage.overview?.connected==true,!car.offline,let power = live.power { powers = Array((powers+[power]).suffix(60)) }
            }
    }

    @ViewBuilder var chargingPanel: some View {
        HStack {
            Image(systemName:"bolt.fill").foregroundStyle(tint).symbolEffect(.pulse,isActive:!reduce)
            Text("目标 \(digits(live.target.map { Double($0) },0))%")
            Spacer()
            Text(live.finish.map { "预计 " + String($0.timestamp.suffix(5)) + " 完成" } ?? "等待充电估时")
        }.font(.subheadline)
        if garage.enabled("chargePlaces") && !garage.enabled("privacy") {
            ChargingLocation(fence:live.place)
        }
        if garage.enabled("chargeCharts") {
            LiveChargeGraph(fallback:powers)
        } else {
        Chart(powers.indices,id:\.self) { i in
            LineMark(x:.value("采样",i),y:.value("功率",powers[i])).foregroundStyle(tint)
        }.chartXAxis(.hidden).chartYAxis(.hidden).frame(height:64).accessibilityLabel("最近充电功率")
        }
        HStack {
            Metric(label:"功率",value:digits(live.power),unit:"kW")
            Metric(label:"电压",value:digits(live.volts,0),unit:"V")
            Metric(label:"电流",value:digits(live.amps),unit:"A")
        }
        Text("已充 \(digits(live.added,2)) kWh  ·  估算 ¥\(digits(live.added.flatMap { (live.electric ?? 0)>0 ? $0*(live.electric ?? 0) : nil },2))").font(.caption)
    }

    @ViewBuilder var drivingPanel: some View {
        if let points=live.path,!points.isEmpty {
            RoutePreview(points:points,cursor:points.count-1,plan:plan?.name==live.destination ? plan:nil).frame(height:180).clipShape(RoundedRectangle(cornerRadius:16))
        }
        HStack {
            Metric(label:"速度",value:digits(car.speed,0),unit:"km/h")
            Metric(label:"里程",value:digits(live.distance),unit:"km")
            Metric(label:"能耗",value:digits(live.distance.flatMap { km in live.energy.map { $0*1000/km } },0),unit:"Wh/km")
        }
        if let start=live.since?.instant { Text(start,style:.timer).monospacedDigit() }
        if let name=live.destination {
            HStack {
                Text(name).bold()
                Spacer()
                if let minutes=live.minutes,let now=garage.overview?.now.instant {
                    Text("预计 \(now.addingTimeInterval(minutes*60),style:.time) 到达").font(.caption)
                }
            }
            Text("余 \(digits(live.remaining)) km · \(digits(live.minutes,0)) 分钟 · 到达 \(digits(live.arrival,0))%").font(.caption)
        }
        NavigationLink("打开实时路线与导航") { QueryView(name:"实时行程") }.buttonStyle(.bordered)
    }
}

struct ChargingLocation: View {
    @EnvironmentObject var garage: Garage
    let fence: String?
    @State private var station = ""
    @State private var looking = false
    private var label: String {
        if let fence, !fence.isEmpty {return fence}
        if !station.isEmpty {return station}
        return looking ? "正在获取充电地点" : "充电地点暂不可用"
    }
    private var key:String {
        let minute=String(garage.overview?.now.prefix(16) ?? "")
        return "\(minute)-\(fence ?? "")-\(garage.revision)"
    }
    var body: some View {
        Label(label,systemImage:"mappin.and.ellipse")
            .font(.subheadline.bold()).fixedSize(horizontal:false,vertical:true)
            .task(id:key) {
                guard (fence ?? "").isEmpty, let client=garage.client else{return}
                looking=true
                defer {looking=false}
                var query=Period(today:garage.today).query(garage.selected)
                query["view"]="chargingPlace"
                let name:String?=try? await client.read("dashboard",query)
                if !Task.isCancelled {station=name ?? ""}
            }
    }
}
