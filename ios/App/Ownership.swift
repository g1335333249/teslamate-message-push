import SwiftUI

struct RecordExpense:View {
    let entry:Expense
    var success:()->Void = {}
    @EnvironmentObject var garage:Garage
    @Environment(\.dismiss) var dismiss
    @State private var failed=false
    var body:some View {
        ExpenseEditor(entry:entry,bill:nil){item in
            guard let service=garage.client else{return}
            let scope=garage.scope
            do {
                let q=Period(today:item.Day).query(garage.selected)
                let _:Finance = try await service.read("finance",q,body:JSONEncoder().encode(item))
                guard garage.scope==scope else{return}
                success();garage.revision+=1;dismiss()
            } catch {failed=true}
        }.alert("未能确认保存结果，请刷新账本核对后再试",isPresented:$failed){Button("知道了"){}}
    }
}

struct TripLedger:View {
    let trip:Journey
    @EnvironmentObject var garage:Garage
    @State private var draft:Expense?
    var body:some View {
        Panel {
            SectionTitle(title:"行程费用",detail:"关联 #\(trip.ID)")
            HStack {
                ForEach(["停车","高速","其他"],id:\.self){category in
                    Button("+ "+category){draft=Expense(Day:String(trip.End.prefix(10)),Category:category,Trip:trip.ID)}
                }
            }.buttonStyle(.bordered)
            NavigationLink("查看出行账单"){JourneyCosts(trips:[trip])}
        }.sheet(item:$draft){item in RecordExpense(entry:item).privacyShield()}
    }
}

struct JourneyCosts:View {
    let trips:[Journey]
    @EnvironmentObject var garage:Garage
    var body:some View {
        let ids=Set(trips.map(\.ID))
        let km=trips.reduce(0){$0+$1.KM}
        let estimated=trips.compactMap(\.Price)
        List {
            Remote(key:garage.scope+String(garage.revision)) {client -> Finance in
                var query=garage.period.query(garage.selected)
                query["linked"]=ids.sorted().map(String.init).joined(separator:",")
                return try await client.read("finance",query)
            } content:{ data in
                let items=(data.Expenses ?? []).filter{ids.contains($0.Trip ?? 0)}
                let total=items.reduce(0.0){$0+$1.Amount}
                Section("\(ids.count) 段行程 · \(digits(km)) km"){
                    LabeledContent("关联实付",value:"¥"+digits(total,2))
                    if estimated.count==trips.count {
                        LabeledContent("按配置电价估算电费",value:"¥"+digits(estimated.reduce(0,+),2))
                        LabeledContent("含估算电费合计",value:"¥"+digits(total+estimated.reduce(0,+),2))
                    } else {Text("电价或耗电不完整，未加计电费。").font(.caption)}
                }
                ForEach(items){e in LabeledContent(e.Day+" · "+e.Category,value:"¥"+digits(e.Amount,2))}
            }
        }.navigationTitle("出行账单")
    }
}

struct Ownership:View {
    let data:Finance
    @EnvironmentObject var garage:Garage
    @State private var valuation=""
    @State private var budget=""
    private var month:String {String(garage.period.to.prefix(7))}
    private var cost: Double? {
        guard let original=Double(garage.profile.price),original>0,let current=Double(valuation),current>=0,current<=original else{return nil}
        return original-current
    }
    var body:some View {
        Section("持有成本估算"){
            TextField("车辆当前估值（元）",text:$valuation).keyboardType(.decimalPad)
            if let cost,let km=data.AllKM,km>0 {
                LabeledContent("估算折旧",value:"¥"+digits(cost,0))
                LabeledContent("含折旧每公里",value:"¥"+digits((cost+(data.AllTotal ?? 0))/km,3))
                Text("以全部已记支出和累计行程里程计算。若车贷本金也已记账，会与折旧重复。未补录充电 \(data.Unpriced ?? 0) 次。").font(.caption)
            } else {Text("请先在车辆档案中填写购车价，并输入不高于购车价的估值。").font(.caption)}
        }
        .onAppear {valuation=garage.local("valuation","")}
        .onChange(of:valuation){_,value in garage.store("valuation",value)}
        Section("月度预算 · "+month) {
            TextField("每月预算（元）",text:$budget).keyboardType(.decimalPad)
            if let limit=Double(budget),limit>0,limit.isFinite {
                let used=data.Monthly?[month] ?? 0
                ProgressView(value:min(1,max(0,used/limit)))
                LabeledContent("选定范围内已记",value:"¥"+digits(used,2))
                if used>limit { Text("已超支 ¥"+digits(used-limit,2)).foregroundStyle(.orange) }
                if garage.period.from==month+"-01",garage.period.to==garage.today,
                   let days=Calendar.current.range(of:.day,in:.month,for:garage.period.end),
                   let elapsed=Double(garage.today.suffix(2)),elapsed>0 {
                    let forecast=used*Double(days.count)/elapsed
                    LabeledContent("按日均预计全月",value:"¥"+digits(forecast,2))
                    if forecast>limit {Text("预计超支 ¥"+digits(forecast-limit,2)).foregroundStyle(.orange)}
                }
            }
        }.onAppear{budget=garage.local("monthlyBudget","")}
        .onChange(of:budget){_,value in garage.store("monthlyBudget",value)}
    }
}
