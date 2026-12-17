import SwiftUI
import Charts
import MapKit

struct LiveState: Codable {
    let sensors: [String:Bool]?
    let issues: [String]?
    let tires: [Double?]?
    let power, amps, volts, added, electric, distance, energy, lostKM: Double?
    let target, loss: Int?
    let finish, since, place, fixAt, destination: String?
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

// A scalable side profile drawn in points, with distinct glass, rocker and wheel layers.
struct TouringCar: View {
    var paint: Color
    var extended: Bool
    var body: some View {
        Canvas { c, size in
            let scale = min(size.width / 360, size.height / 122)
            c.translateBy(x: (size.width-360*scale)/2, y: 0)
            c.scaleBy(x: scale,y: scale)
            c.fill(Path(ellipseIn: CGRect(x: 14,y: 98,width: 330,height: 22)),with: .color(.black.opacity(0.4)))
            let roof: CGFloat = extended ? 83 : 109
            var shell = Path()
            shell.move(to: CGPoint(x: 10,y: 86))
            shell.addQuadCurve(to: CGPoint(x: 14,y: 46), control: CGPoint(x: 5,y: 68))
            shell.addCurve(to: CGPoint(x: 182,y: 11),control1: CGPoint(x: 51,y: 47),control2: CGPoint(x: roof-14,y: 1))
            shell.addCurve(to: CGPoint(x: 268,y: 48), control1: CGPoint(x: 218,y: 15), control2: CGPoint(x: 246,y: 39))
            shell.addQuadCurve(to: CGPoint(x: 350,y: 80),control: CGPoint(x: 344,y: 56))
            shell.addLine(to: CGPoint(x: 345,y: 96))
            shell.addQuadCurve(to: CGPoint(x: 10,y: 86),control: CGPoint(x: 92,y: 104))
            c.fill(shell,with: .linearGradient(Gradient(colors:[.white,paint,.white.opacity(0.93),paint,paint.opacity(0.4)]),startPoint: CGPoint(x: 180,y: 8),endPoint: CGPoint(x: 175,y: 105)))
            c.stroke(shell,with: .color(.white.opacity(0.45)),lineWidth: 1)
            var glass = Path()
            glass.move(to: CGPoint(x: 46,y: 43))
            glass.addCurve(to: CGPoint(x: 255,y: 49),control1: CGPoint(x: roof,y: 12),control2: CGPoint(x: 176,y: -6))
            glass.closeSubpath()
            c.fill(glass,with: .linearGradient(Gradient(colors:[.ink,.black,.teal.opacity(0.8)]),startPoint: CGPoint(x: 90,y: 50),endPoint: CGPoint(x: 135,y: -12)))
            for x: CGFloat in [90,160,236] {
                var seam = Path()
                seam.move(to: CGPoint(x:x+8,y: x == 160 ? 15 : 34))
                seam.addLine(to:CGPoint(x:x,y:47))
                c.stroke(seam,with:.color(.ink),lineWidth:4)
                seam.addLine(to:CGPoint(x:x+5,y:91))
                c.stroke(seam,with:.color(.ink.opacity(0.35)),lineWidth:0.7)
            }
            for x: CGFloat in [108,179] {
                c.fill(Path(roundedRect:CGRect(x:x,y:56,width:16,height:2.5),cornerRadius:1),with:.color(.ink))
            }
            for x: CGFloat in [69,285] {
                c.drawLayer { wheel in
                    wheel.translateBy(x:x,y:87)
                    for (r,color) in [(CGFloat(28),Color.black),(21,.gray),(18,.ink),(5,.white)] {
                        wheel.fill(Path(ellipseIn:CGRect(x:-r,y:-r,width:2*r,height:2*r)),with:.color(color))
                    }
                    for _ in 0..<10 {
                        wheel.rotate(by:.degrees(36))
                        wheel.fill(Path(CGRect(x:3,y:0,width:16,height:2)),with:.color(.white.opacity(0.6)))
                    }
                }
            }
            c.fill(Path(roundedRect:CGRect(x:13,y:51,width:24,height:5),cornerRadius:2),with:.color(.red))
            c.fill(Path(roundedRect:CGRect(x:304,y:61,width:28,height:4),cornerRadius:2),with:.color(.white))
        }.aspectRatio(360.0/122,contentMode:.fit).accessibilityHidden(true)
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
            ProgressView(value: Double(car.battery ?? 0),total:100).tint(tint)
            if charging { chargingPanel }
            else if driving { drivingPanel }
            else {
                TouringCar(paint:profile.paint,extended:profile.model.contains("Y L"))
                HStack {
                    Label(live.place?.isEmpty == false ? live.place! : "停车详情",systemImage:"parkingsign.circle.fill")
                    Spacer()
                    if let start = live.since?.instant { Text(start,style:.timer).monospacedDigit() }
                }
                if let loss = live.loss {
                    Text("停车掉电 \(loss)%  ·  续航减少 \(digits(live.lostKM)) km").font(.caption)
                }
            }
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
        Chart(powers.indices,id:\.self) { i in
            LineMark(x:.value("采样",i),y:.value("功率",powers[i])).foregroundStyle(tint)
        }.chartXAxis(.hidden).chartYAxis(.hidden).frame(height:64).accessibilityLabel("最近充电功率")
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
