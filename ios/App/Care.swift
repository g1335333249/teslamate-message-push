import SwiftUI
import UserNotifications
import MapKit
import Charts

struct CarePlan:Identifiable,Codable {
    var id=UUID()
    var name="轮胎换位"
    var deadline=Date().addingTimeInterval(86400*30)
    var mileage=""
    var amount=""
    var note=""
    var byDate=true
    var done=false
    var reminder:String {"care."+id.uuidString}
    func due(_ km:Double?)->Bool{
        (byDate && deadline<=Date()) || (Double(mileage).map{(km ?? -1)>=$0} ?? false)
    }
}

struct VehicleCare:View {
    @EnvironmentObject var garage:Garage
    @State var profile=VehicleProfile()
    @State var draft:CarePlan?
    @State var history=false
    var plans:[CarePlan]{garage.local("care",[])}
    func put(_ plan:CarePlan) {
        var updated=plans.filter{$0.id != plan.id};updated.append(plan);garage.store("care",updated)
    }
    var body:some View{
        List{
            Section {
                TouringCar(paint:profile.paint,extended:profile.model.contains("Y L")).padding().background(Color.ink,in:RoundedRectangle(cornerRadius:16))
                DisclosureGroup("车辆档案 · "+profile.model){
                    TextField("车型",text:$profile.model)
                    Picker("车身颜色",selection:$profile.color){
                        ForEach(Array(["珍珠白","深海蓝","烈焰红","星空灰","纯黑"].enumerated()),id:\.offset){idx,name in Text(name).tag(idx)}
                    }
                    TextField("交付日期",text:$profile.delivery)
                    TextField("轮毂尺寸",text:$profile.wheels)
                    TextField("新车容量 kWh",text:$profile.capacity).keyboardType(.decimalPad)
                    TextField("购车价（元）",text:$profile.price).keyboardType(.decimalPad)
                    TextField("保险公司",text:$profile.company)
                    Text("本机自动保存 · 车身为示意图").font(.caption)
                }
            }
            Section("停车助手"){
                let live=garage.car?.live
                if garage.car?.state != "driving",let p=live?.fix,p.count==2 {
                    let coord=CLLocationCoordinate2D(latitude:p[0],longitude:p[1])
                    Map { Marker("最后上报",coordinate:coord) }.frame(height:172)
                    Text((live?.place ?? "")+" · "+(live?.fixAt?.timestamp ?? "定位时间未知")).font(.caption)
                    Button("步行导航到车辆"){
                        let car=MKMapItem(placemark:MKPlacemark(coordinate:coord))
                        car.name="停车位置";car.openInMaps(launchOptions:[MKLaunchOptionsDirectionsModeKey:MKLaunchOptionsDirectionsModeWalking])
                    }
                } else { NavigationLink("查询最新位置"){QueryView(name:"查位置")} }
                NavigationLink("本次停车与哨兵"){QueryView(name:"查停车")}
            }
            Section("胎压 · bar") {
                if let tires=garage.car?.live?.tires,tires.count==4 {
                    Grid(horizontalSpacing:28,verticalSpacing:14) {
                        GridRow {wheel("左前",tires[0]);Image(systemName:"car.side");wheel("右前",tires[1])}
                        GridRow {wheel("左后",tires[2]);Image(systemName:"car.rear");wheel("右后",tires[3])}
                    }.frame(maxWidth:.infinity)
                    if garage.enabled("tireTrend"){TireChart()}
                }
                NavigationLink("胎压与告警"){QueryView(name:"查胎压")}
            }
            Section("保养与保险 · 本机"){
                Button("新建提醒",systemImage:"plus.circle"){draft=CarePlan()}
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
        .onAppear{profile=garage.profile}
        .onChange(of:profile){_,new in garage.store("profile",new)}
        .sheet(item:$draft){ plan in PlanEditor(plan:plan){put($0)}.privacyShield() }
    }
    func wheel(_ title:String,_ pressure:Double?)->some View{Metric(label:title,value:digits(pressure,2))}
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
                TextField("费用（元，仅作记录）",text:$plan.amount).keyboardType(.decimalPad)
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

struct TireChart:View {
    struct Row:Decodable {let At:String;let Raw:[Double]}
    @EnvironmentObject var garage:Garage
    var body:some View{
        Remote(key:garage.scope){client -> [Row] in
            var q=Period.quick("今年",today:garage.today).query(garage.selected);q["view"]="tireTrend"
            return try await client.read("dashboard",q)
        } content:{rows in
            if rows.count>1 {
                Chart{
                    ForEach(0..<4,id:\.self){wheel in
                        ForEach(rows.suffix(30),id:\.At){r in
                            LineMark(x:.value("日期",String(r.At.prefix(10))),y:.value("bar",r.Raw[wheel]))
                                .foregroundStyle(by:.value("轮位",["左前","右前","左后","右后"][wheel]))
                        }
                    }
                }.chartXAxis(.hidden).frame(height:168)
                Text("今年最近 30 个采样日").font(.caption)
            }else{Text("等待连续两天的胎压采样").font(.caption)}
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
