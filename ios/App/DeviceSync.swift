import SwiftUI
import UserNotifications

struct PersonalCopy:Codable {
    struct Values:Codable {
        let profile:VehicleProfile
        let care:[CarePlan]
        let stars:Set<Int>
        let favorites:Set<String>
        let monthlyBudget,valuation:String
    }
    let Revision:Int
    let Saved:String
    let Data:Values?
}

struct DeviceSync:View {
    @EnvironmentObject var garage:Garage
    @State private var snapshot:PersonalCopy?
    @State private var confirm=""
    @State private var busy=false
    @State private var message=""
    var body:some View {
        List {
            Section("车辆 #\(garage.selected)") {
                Text("同步车辆档案、养护计划、收藏的行程和查询、月预算与估值。该车辆的其他管理员也能读取。")
                Text("照片、地点别名、行程备注、设备密码、通知权限和本机提醒不上传。").foregroundStyle(.secondary)
                if let snapshot {
                    LabeledContent("服务端版本",value:String(snapshot.Revision))
                    if let v=snapshot.Data {
                        LabeledContent("上次上传",value:snapshot.Saved.timestamp)
                        Text("\(v.care.count) 个计划 · \(v.stars.count) 段收藏行程")
                    }
                }
            }
            Button("刷新服务端版本"){Task{await transfer(false)}}
            Button("将本机资料上传到服务器"){confirm="上传"}.disabled(snapshot==nil)
            Button("将服务端资料恢复到本机"){confirm="恢复"}.disabled(snapshot?.Data==nil)
            if !message.isEmpty {Text(message)}
        }.disabled(busy).navigationTitle("设备同步")
            .task{await transfer(false)}
            .confirmationDialog("确认\(confirm)并覆盖目标端资料？",isPresented:Binding(get:{!confirm.isEmpty},set:{if !$0{confirm=""}})){
                if confirm=="上传" { Button("覆盖服务器",role:.destructive){Task{await transfer(true)}} }
                else {Button("覆盖本机",role:.destructive){restore()}}
            } message:{Text("恢复时会取消本机原有养护提醒，请在新计划中重新开启。")}
    }
    func transfer(_ write:Bool) async {
        guard let service=garage.client,!busy else{return}
        let scope=garage.scope
        busy=true;defer{busy=false}
        do {
            var body:Data?
            if write,let snapshot {
                let values=PersonalCopy.Values(profile:garage.profile,care:garage.local("care",[]),stars:garage.local("stars",[]),favorites:garage.local("favorites",[]),monthlyBudget:garage.local("monthlyBudget",""),valuation:garage.local("valuation",""))
                body=try JSONEncoder().encode(PersonalCopy(Revision:snapshot.Revision,Saved:"",Data:values))
            }
            let result:PersonalCopy=try await service.read("personal",["car":String(garage.selected)],body:body)
            guard garage.scope==scope,!Task.isCancelled else{return}
            snapshot=result;message=write ? "上传成功":"已读取服务器版本"
        } catch { message=error.localizedDescription;snapshot=nil }
    }
    func restore(){
        guard let value=snapshot?.Data else{return}
        let plans:[CarePlan]=garage.local("care",[])
        UNUserNotificationCenter.current().removePendingNotificationRequests(withIdentifiers:plans.map(\.reminder))
        garage.store("profile",value.profile);garage.store("care",value.care)
        garage.store("stars",value.stars);garage.store("favorites",value.favorites)
        garage.store("valuation",value.valuation);garage.store("monthlyBudget",value.monthlyBudget)
        message="已恢复，日期提醒需重新保存计划"
    }
}

struct EventLink:Identifiable {
    let id=UUID()
    let car:Int
    let kind,day:String
    let time:Int
}

struct EventDestination:View {
    @EnvironmentObject var garage:Garage
    @Environment(\.dismiss) var dismiss
    let event:EventLink
    var body:some View {
        NavigationStack {
            Group {
                if event.car != garage.selected {Text("请切换至推送对应的车辆")}
                else if event.kind=="drive_end" {
                    Remote(key:event.id.uuidString){ client -> JourneyPage in
                        try await client.read("journal",["car":String(event.car),"from":event.day,"to":event.day,"near":String(event.time)])
                    } content:{ page in
                        if let drive=page.rows.first {
                            JourneyDetail(trip:drive,params:["car":String(event.car),"from":String(drive.Start.prefix(10)),"to":String(drive.Start.prefix(10))])
                        }else{EmptyState(text:"暂无匹配行程，等待 TeslaMate 写入后请查看行程")}
                    }
                } else if ["charge_end","charge_interrupted"].contains(event.kind) {
                    let q=["car":String(event.car),"from":event.day,"to":event.day]
                    Remote(key:event.id.uuidString){client -> Finance in try await client.read("finance",q)} content:{ data in
                        List {
                            let matches=(data.Bills ?? []).filter{abs(($0.EndAt ?? 0)-event.time)<=300}
                            if let bill=matches.min(by:{abs(($0.EndAt ?? 0)-event.time)<abs(($1.EndAt ?? 0)-event.time)}) {
                                Text(bill.Station+" · "+bill.Date)
                                BillInfo(bill:bill)
                                if garage.enabled("chargeCharts"){ChargeCompareLink(bill:bill)}
                            } else {Text("暂无时间匹配的充电记录，请查看账本")}
                            NavigationLink("全部充电记录"){Ledger(initial:1)}
                        }.navigationTitle("充电完成")
                    }
                } else if ["drive_start","charge_start"].contains(event.kind){Home()}
                else {VehicleCare()}
            }.toolbar {ToolbarItem(placement:.cancellationAction){Button("关闭"){dismiss()}}}
        }.privacyShield()
    }
}

private struct ChargeCompareLink:View {
    let bill:Finance.Bill
    var body:some View { NavigationLink("查看功率曲线"){ ChargeCompare(rows:[bill]) } }
}
