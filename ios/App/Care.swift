import SwiftUI
import UserNotifications
import MapKit

struct CarePlan:Identifiable,Codable {
    var id=UUID()
    var name="轮胎换位"
    var deadline=Date().addingTimeInterval(86400*30)
    var mileage=""
    var amount=""
    var note=""
    var byDate=true
    var done=false
    var accounted:Bool?
    var reminder:String {"care."+id.uuidString}
    func due(_ km:Double?)->Bool{
        (byDate && deadline<=Date()) || (Double(mileage).map{(km ?? -1)>=$0} ?? false)
    }
}

struct VehicleCare:View {
    @AppStorage(MapCoordinates.preference) private var correctMap = MapCoordinates.defaultCorrection
    @EnvironmentObject var garage:Garage
    @State var profile=VehicleProfile()
    @State var draft:CarePlan?
    @State private var billing:CarePlan?
    @State private var history = TireHistory()
    private var trendKey: String? {
        guard garage.enabled("tireTrend"), garage.selected > 0, let now = garage.overview?.now else { return nil }
        // The service samples at most once an hour. Ignore ten-second overview updates.
        return garage.scope + "|" + String(now.prefix(13))
    }

    @MainActor private func loadTrend(force: Bool = false) async {
        guard let key = trendKey, let client = garage.client else {
            history = TireHistory()
            return
        }
        let scope = garage.scope
        guard let request = history.begin(scope: scope, key: key, force: force) else { return }
        var query = Period.quick("今年", today: garage.today).query(garage.selected)
        query["view"] = "tireTrend"
        do {
            let rows: [TireSample] = try await client.read("dashboard", query)
            try Task.checkCancellation()
            guard garage.scope == scope, garage.client === client, trendKey == key else { return }
            history.finish(request, key: key, rows: rows)
        } catch {
            if !Task.isCancelled, garage.scope == scope, trendKey == key {
                history.fail(request, message: error.localizedDescription)
            }
        }
    }

    var plans:[CarePlan]{garage.local("care",[])}
    func put(_ plan:CarePlan) {
        var updated=plans.filter{$0.id != plan.id};updated.append(plan);garage.store("care",updated)
    }
    var body:some View{
        List{
            Section {
                VehicleArtwork(finish: profile.finish)
                    .equatable()
                    .padding(.vertical, 16)
                    .background(LinearGradient(colors: [.ink, Color(red: 0.05, green: 0.28, blue: 0.30)],
                                               startPoint: .bottomLeading, endPoint: .topTrailing))
                    .clipShape(RoundedRectangle(cornerRadius: 20))
                DisclosureGroup("车辆档案 · "+profile.model){
                    TextField("车型",text:$profile.model)
                    Picker("车身颜色",selection:$profile.color){
                        ForEach(VehicleFinish.allCases, id: \.rawValue) { finish in
                            Text(finish.title).tag(finish.rawValue)
                        }
                    }
                    TextField("交付日期",text:$profile.delivery)
                    TextField("轮毂尺寸",text:$profile.wheels)
                    TextField("新车容量 kWh",text:$profile.capacity).keyboardType(.decimalPad)
                    TextField("购车价（元）",text:$profile.price).keyboardType(.decimalPad)
                    TextField("保险公司",text:$profile.company)
                    Text("本机自动保存 · 车辆图片采用 Model Y L 配置").font(.caption)
                }
            }
            Section("停车助手"){
                NavigationLink("车位、停车费与找车"){ParkingDesk()}
                let live=garage.car?.live
                if garage.car?.state != "driving", let p = live?.fix,
                   let coord = MapCoordinates(correct: correctMap).point(p) {
                    Map(initialPosition: .region(MKCoordinateRegion(center: coord, latitudinalMeters: 420, longitudinalMeters: 420))) {
                        Marker("最后上报", coordinate: coord)
                    }
                    .id([coord.latitude, coord.longitude])
                    .frame(height: 172)
                    Text((live?.place ?? "")+" · "+(live?.fixAt?.timestamp ?? "定位时间未知")).font(.caption)
                    if garage.enabled("navigate") { Button("步行导航到车辆"){
                        let car=MKMapItem(placemark:MKPlacemark(coordinate:coord))
                        car.name="停车位置";car.openInMaps(launchOptions:[MKLaunchOptionsDirectionsModeKey:MKLaunchOptionsDirectionsModeWalking])
                    } }
                } else { NavigationLink("查询最新位置"){QueryView(name:"查位置")} }
                NavigationLink("本次停车与哨兵"){QueryView(name:"查停车")}
            }
            Section("胎压 · bar") {
                if let live = garage.car?.live {
                    TireReadings(values: live.tires ?? []).equatable()
                }
                if trendKey != nil {
                    TireTrend(rows: history.rows, message: history.message).equatable()
                }
                NavigationLink("胎压与告警"){QueryView(name:"查胎压")}
            }
            Section("保养与保险 · 本机"){
                Button("新建提醒",systemImage:"plus.circle"){draft=CarePlan()}
                ForEach(plans.filter{$0.done && $0.accounted != true && (ChargeCost.total($0.amount) ?? 0)>0}) { plan in
                    if garage.enabled("ledger") {
                        Button("将"+plan.name+"记入账本 · ¥"+plan.amount){billing=plan}
                    }
                }
                ForEach(plans.sorted{$0.deadline<$1.deadline}){ plan in
                    Button { draft=plan } label:{
                        VStack(alignment:.leading){
                            Text(plan.name+" · "+(plan.done ? "已完成":plan.due(garage.car?.km) ? "已到期":"计划中")).bold()
                            Text((plan.byDate ? plan.deadline.formatted(date:.numeric,time:.omitted):"")+(plan.mileage.isEmpty ? "":" · "+plan.mileage+" km")+" "+plan.note).font(.caption)
                        }.foregroundStyle(plan.due(garage.car?.km) && !plan.done ? Color.orange:Color.primary)
                    }.swipeActions{
                        Button("删除",role:.destructive){
                            garage.store("care",plans.filter{$0.id != plan.id})
                            UNUserNotificationCenter.current().removePendingNotificationRequests(withIdentifiers:[plan.reminder])
                        }
                    }
                }
            }
            Section("异常事件"){
                ForEach(garage.car?.live?.issues ?? [],id:\.self){issue in Label(issue,systemImage:"exclamationmark.triangle").foregroundStyle(.orange)}
                NavigationLink("历史告警与提醒"){IncidentHistory()}
            }
        }.navigationTitle("车辆与养护")
        // Keep the request outside the lazy List rows. Recycling a row must not restart it.
        .task(id: trendKey) { await loadTrend() }
        .refreshable {
            await garage.refresh()
            await loadTrend(force: true)
        }
        .onAppear { profile = garage.profile }
        .onChange(of:profile){_,new in garage.store("profile",new)}
        .sheet(item:$billing){plan in
            RecordExpense(entry:Expense(Day:garage.today,Category:plan.name=="保险续保" ? "保险":"保养",Note:plan.name,Amount:ChargeCost.total(plan.amount) ?? 0)){
                var updated=plan;updated.accounted=true;put(updated)
            }.privacyShield()
        }
        .sheet(item:$draft){ plan in PlanEditor(plan:plan){put($0)}.privacyShield() }
    }
}

struct PlanEditor:View {
    @State var plan:CarePlan
    let save:(CarePlan)->Void
    @Environment(\.dismiss) var dismiss
    @State var warning=""
    @State var busy=false
    var body:some View{
        NavigationStack{
            Form{
                Picker("项目",selection:$plan.name){ForEach(["轮胎换位","空调滤芯","雨刮器","制动液","保险续保","其他"],id:\.self){Text($0)}}
                TextField("备注",text:$plan.note)
                TextField("费用（元，完成后可转入账本）",text:$plan.amount).keyboardType(.decimalPad)
                Toggle("按日期提醒",isOn:$plan.byDate)
                if plan.byDate {DatePicker("提醒时间",selection:$plan.deadline)}
                TextField("目标总里程 km（选填）",text:$plan.mileage).keyboardType(.numberPad)
                Text("日期提醒使用本地通知，里程提醒在 App 获取新读数时检查。").font(.footnote)
                Toggle("已完成",isOn:$plan.done)
                if !warning.isEmpty{Text(warning);Button("仅保存记录"){save(plan);dismiss()}}
            }.navigationTitle("养护计划").toolbar {
                Button("保存"){
                    busy=true
                    Task {
                        let center=UNUserNotificationCenter.current()
                        center.removePendingNotificationRequests(withIdentifiers:[plan.reminder])
                        if !plan.done && plan.byDate && plan.deadline>Date(){
                            do{
                                guard try await center.requestAuthorization(options:[.alert,.sound]) else{throw AccessError.invalidResponse}
                                let content=UNMutableNotificationContent()
                                content.title="行迹 · "+plan.name;content.body="车辆养护计划已到期";content.sound = .default
                                let when=Calendar.current.dateComponents([.year,.month,.day,.hour,.minute],from:plan.deadline)
                                try await center.add(UNNotificationRequest(identifier:plan.reminder,content:content,trigger:UNCalendarNotificationTrigger(dateMatching:when,repeats:false)))
                            } catch{warning="未能设置通知，请检查系统权限。";busy=false;return}
                        }
                        save(plan);dismiss()
                    }
                }.disabled(busy || (!plan.byDate && (Double(plan.mileage) ?? 0)<=0))
            }
        }
    }
}

struct IncidentHistory:View {
    @EnvironmentObject var garage:Garage
    var body:some View{
        Remote(key:garage.scope){client -> [Delivery] in
            let records:[Delivery]?=try await client.read("records")
            return (records ?? []).filter{r in r.Car==garage.selected && ["未","异常","提醒","胎压","掉电","告警","中断","离线","下降","过高","过低"].contains{r.Kind.contains($0)}}
        } content:{ rows in
            List(rows,id:\.ID){r in LabeledContent(r.Kind,value:r.At.timestamp)}
                .overlay{if rows.isEmpty {EmptyState(text:"暂无告警记录")}}
        }.navigationTitle("历史告警")
    }
}
