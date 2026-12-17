import SwiftUI
import Charts

struct Spending:View {
    let data:Finance
    var body:some View {
        Section("用车成本 · 已记") {
            if data.KM>0 {
                LabeledContent("每公里充电费",value:"¥"+digits(data.Electric/data.KM,3))
                LabeledContent("综合百公里",value:"¥"+digits(data.Total*100/data.KM,2))
            }
            if let fuel=data.Fuel {LabeledContent("同里程估算油费减充电费",value:"¥"+digits(fuel,2))}
            if data.Total>0 {
                Chart(data.Categories.keys.sorted(),id:\.self){ name in
                    SectorMark(angle:.value("支出",data.Categories[name] ?? 0),innerRadius:.ratio(0.66),angularInset:1.5)
                        .cornerRadius(4).foregroundStyle(by:.value("类型",name))
                }.frame(height:195)
            }
            if let monthly=data.Monthly,monthly.count>1{
                let keys=monthly.keys.sorted()
                SeriesChart(numbers:keys.map{monthly[$0]},labels:keys,unit:"元")
            }
            let rows=(data.Bills ?? []).filter{($0.Used ?? 0)>0 && ($0.Added ?? 0)>0}
            let used=rows.reduce(0){$0+($1.Used ?? 0)}
            let loss=used-rows.reduce(0){$0+($1.Added ?? 0)}
            if used>0 && loss>=0 {
                LabeledContent("充电损耗",value:digits(loss,2)+" kWh · "+digits(100*loss/used)+"%")
                let cost=rows.reduce(0.0){sum,b in
                    sum+max(0,1-(b.Added ?? 0)/(b.Used ?? 1))*(b.Cost ?? 0)
                }
                LabeledContent("已记金额按损耗比例折算",value:"¥"+digits(cost,2))
            }
        }
    }
}

struct BillInfo:View {
    let bill:Finance.Bill
    var body:some View {
        if let f=bill.Extras,!f.Rate.isEmpty{
            Text((f.Basis=="Used" ? "用电量":"充入量")+" × "+f.Rate+" 元/kWh").font(.caption)
        } else if let cost=bill.Cost,let q=bill.billingEnergy(useAdded:false){
            Text("综合单价 "+digits(cost/q,4)+" 元/kWh").font(.caption)
        }
        if let f=bill.Extras,f.Service+f.Parking+f.Discount>0 {
            Text("服务 ¥"+digits(f.Service,2)+" · 停车 ¥"+digits(f.Parking,2)+" · 优惠 ¥"+digits(f.Discount,2)).font(.caption)
        }
        if let cost=bill.Estimate {Text("家充分时估算 ¥"+digits(cost,2)).font(.caption).foregroundStyle(.secondary)}
    }
}

struct BatchBills:View {
    let rows:[Finance.Bill]
    let save:([Expense]) async -> Void
    @Environment(\.dismiss) var dismiss
    @EnvironmentObject var garage:Garage
    @State var rate=""
    @State var tariff=false
    @State var ids=Set<Int>()
    @State var busy=false
    func entry(_ b:Finance.Bill)->Expense? {
        let amount:Double
        var fees:Fees?
        if tariff {
            guard let cost=b.Estimate else{return nil};amount=(cost*100).rounded()/100
        } else {
            guard let q=b.billingEnergy(useAdded:false),let v=ChargeCost.total(rate,kWh:q) else{return nil}
            amount=v
            fees=Fees(Service:0,Parking:0,Discount:0,Basis:(b.Used ?? 0)>0 ? "Used":"Added",Rate:rate.trimmingCharacters(in:.whitespaces).replacingOccurrences(of:",",with:"."))
        }
        return Expense(Day:String(b.Date.prefix(10)),Category:"充电",Session:b.ID,Amount:amount,Extras:fees)
    }
    var body:some View {
        NavigationStack {
            let eligible=rows.compactMap(entry)
            let items=eligible.filter{ids.contains($0.Session)}
            List {
                Picker("计价",selection:$tariff){Text("统一单价").tag(false);Text("家充分时").tag(true)}.pickerStyle(.segmented)
                if !tariff {TextField("元/kWh · 优先用电量，缺失时用充入量",text:$rate).keyboardType(.decimalPad)}
                else {Text("仅包含匹配家充围栏、已配置分时电价且采样充足的记录。")}
                Button("选择可计费的前 100 条"){ids=Set(eligible.prefix(100).map(\.Session))}
                ForEach(rows,id:\.ID){b in
                    let item=entry(b)
                    Button {
                        ids.formSymmetricDifference([b.ID])
                    } label:{
                        HStack{
                            Image(systemName:ids.contains(b.ID) && item != nil ? "checkmark.circle.fill":"circle")
                            VStack(alignment:.leading){Text(b.Station);Text(b.Date).font(.caption)}
                            Spacer();Text("¥"+digits(item?.Amount,2))
                        }
                    }.disabled(item==nil)
                }
            }.navigationTitle("批量补录").toolbar {
                ToolbarItem(placement:.cancellationAction){Button("取消"){dismiss()}}
                ToolbarItem(placement:.confirmationAction){
                    Button("保存 \(items.count) 条 · ¥"+digits(items.reduce(0){$0+$1.Amount},2)){
                        if !tariff {garage.store("rate",rate)}
                        busy=true;Task{await save(items);busy=false}
                    }.disabled(items.isEmpty || items.count>100)
                }
            }.disabled(busy)
        }.interactiveDismissDisabled(busy).onAppear{rate=garage.local("rate","")}
    }
}
