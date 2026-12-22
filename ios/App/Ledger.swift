import SwiftUI

struct Ledger: View {
    @EnvironmentObject var garage: Garage
    @State private var section: Int
    @State private var addOnOpen: Bool
    init(initial: Int = 0, add: Bool = false) {
        _section = State(initialValue: initial)
        _addOnOpen = State(initialValue: add)
    }
    @State private var batch=false
    @State private var result: Finance?
    @State private var message: String?
    @State private var loading = false
    @State private var editing: Expense?
    @State private var deleting: Expense?
    @State private var saving = false

    private var query: [String:String] { garage.period.query(garage.selected) }
    private var key: String {
        let flags=garage.enabled("privacy") || !garage.enabled("chargePlaces")
        return "\(garage.selected)-\(garage.period.from)-\(garage.period.to)-\(flags)"
    }

    var body: some View {
        AdaptiveList {
            Section {
                PeriodBar()
                Picker("账单类型", selection: $section) {
                    Text("收支").tag(0); Text("充电").tag(1); Text("充电站").tag(2)
                }.pickerStyle(.segmented)
            }.listRowBackground(Color.clear).listRowInsets(EdgeInsets())
            if section==0, garage.enabled("recurring"), garage.enabled("ledger"),garage.selected>0 {
                Section("周期费用") {
                    Button("添加月付或年付") { editing=Expense(Day:garage.today,Category:"停车",Interval:1) }
                    ForEach(result?.Rules ?? []) { rule in
                        LabeledContent(rule.Category+" · "+rule.Note,value:"¥"+digits(rule.Amount,2))
                        HStack {
                            Text("下次入账 "+rule.Day).font(.caption)
                            Spacer()
                            Button("停止",role:.destructive){deleting=rule}
                        }
                    }
                }
            }
        } trailing: {
            if let message {
                Section {
                    Text(message).foregroundStyle(.orange)
                    Button("重新读取") { Task { await fetch() } }
                }
            }
            if garage.selected == 0 { EmptyState(text: "请先选择车辆") }
            else if loading { ProgressView() }
            else if let data = result {
                switch section {
                case 0: totals(data)
                case 1: bills(data.Bills ?? [])
                default: stations(data.Stations ?? [])
                }
            }
        }.navigationTitle("账本")
        .toolbar {
            ToolbarItem(placement: .topBarLeading) { CarPicker() }
            ToolbarItem(placement: .topBarTrailing) {
                if garage.enabled("ledger") && garage.selected > 0 && garage.period.valid {
                    Button("记一笔", systemImage: "plus.circle.fill") {
                        editing = Expense(Day: garage.period.to, Category: "停车")
                    }
                }
            }
        }
        .task(id: key+String(garage.revision)) {
            await fetch()
            if addOnOpen && garage.enabled("ledger") && garage.selected > 0 {
                addOnOpen=false
                editing=Expense(Day:garage.today,Category:"停车")
            }
        }
        .refreshable { await fetch() }
        .disabled(saving)
        .sheet(item: $editing) { entry in
            ExpenseEditor(entry: entry, bill: result?.Bills?.first { $0.ID == entry.Session },history:result?.Bills ?? []) { updated in
                await save(updated)
            }.privacyShield()
        }
        .sheet(isPresented:$batch){
            BatchBills(rows:(result?.Bills ?? []).filter{$0.Cost==nil}){items in
                await save(Expense(Day:garage.today,Category:"批量",Items:items));batch=false
            }.privacyShield()
        }
        .confirmationDialog("删除记录或停止后续入账？", isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }), presenting: deleting) { item in
            Button("删除", role: .destructive) {
                Task { await save(Expense(recordID: item.recordID, Day: garage.period.to, Category: (item.Interval ?? 0)>0 ? "停止周期":"删除")) }
            }
        }
    }

    @ViewBuilder private func totals(_ data: Finance) -> some View {
        Section {
            VStack(alignment: .leading, spacing: 16) {
                Text("区间已记合计 · 元").font(.caption).foregroundStyle(.white.opacity(0.75))
                Text("¥\(digits(data.Total, 2))").font(.system(.largeTitle, design: .rounded, weight: .bold))
                    .monospacedDigit().foregroundStyle(Color.glow)
                HStack {
                    Metric(label: "充电", value: digits(data.Electric, 2))
                    Metric(label: "其他费用", value: digits(data.Other, 2))
                    Metric(label: "行驶 km", value: digits(data.KM))
                }
            }.foregroundStyle(.white).padding(20)
                .background(Contours()).background(Color.ink).clipShape(RoundedRectangle(cornerRadius: 22))
        }.listRowInsets(EdgeInsets()).listRowBackground(Color.clear)
        Section("年度预算 · \(garage.period.to.prefix(4))") {
            LabeledContent("全年已记", value: "¥\(digits(data.YearTotal, 2))")
            if data.Budget > 0 {
                ProgressView(value: min(data.YearTotal / data.Budget, 1))
                LabeledContent("年度预算", value: "¥\(digits(data.Budget, 2))")
            }
            if garage.enabled("ledger") {
                Button("设置年度预算") { editing = Expense(Day: garage.period.to, Category: "预算", Amount: data.Budget) }
            }
        }
        Spending(data:data)
        if garage.enabled("totalCost") { Ownership(data:data) }
        Section("费用分布") {
            ForEach(data.Categories.keys.sorted(), id: \.self) { category in
                LabeledContent(category, value: "¥\(digits(data.Categories[category], 2))")
            }
            ForEach(data.Summary ?? [], id: \.self) { line in Text(line).font(.footnote) }
            Text("\(data.Missing) 次充电尚未记账").font(.footnote).foregroundStyle(.secondary)
            if garage.enabled("csv") {
                CSVShare(title: "分类汇总", rows: [["分类","金额"]] + data.Categories.keys.sorted().map { [$0, digits(data.Categories[$0], 2)] })
            }
        }
        if let expenses = data.Expenses, !expenses.isEmpty {
            Section("本地费用") {
                ForEach(expenses.sorted { $0.Day > $1.Day }) { item in
                    VStack(alignment: .leading, spacing: 4) {
                        if let trip=item.Trip {Text("行程 #\(trip)").font(.caption).foregroundStyle(Color.forest)}
                        DisclosureGroup("本机票据"){LocalPhoto(key:"receipt-"+item.recordID)}
                        LabeledContent(item.Category, value: "¥\(digits(item.Amount, 2))")
                        Text("\(item.Day)  \(item.Note)").foregroundStyle(.secondary).font(.caption)
                    }.swipeActions {
                        Button("删除", role: .destructive) { deleting = item }
                    }
                }
                if garage.enabled("csv") {
                    CSVShare(title: "本地费用", rows: [["日期","类别","金额","说明"]] + expenses.map { [$0.Day, $0.Category, digits($0.Amount, 2), $0.Note] })
                }
            }
        }
    }

    @ViewBuilder private func bills(_ rows: [Finance.Bill]) -> some View {
        if garage.enabled("ledger") && rows.contains(where:{$0.Cost==nil}) && garage.enabled("mobile") {
            Button("批量补录未记账电费",systemImage:"checklist"){batch=true}
        }
        if rows.isEmpty { EmptyState() }
        if garage.enabled("chargeCharts") && garage.enabled("mobile") && !rows.isEmpty {
            NavigationLink("充电曲线与区间对比") { ChargeCompare(rows:rows) }
        }
        ForEach(rows, id: \.ID) { bill in
            Section {
                LabeledContent(bill.Station, value: bill.Cost == nil ? "待补录" : "¥" + digits(bill.Cost, 2))
                HStack {
                    Metric(label: "充入", value: digits(bill.Added, 2), unit: "kWh")
                    Metric(label: "用电", value: digits(bill.Used, 2), unit: "kWh")
                    Metric(label: "峰值", value: digits(bill.Peak), unit: "kW")
                }
                BillInfo(bill:bill)
                if let ref=EnergyRank.reference(bill,from:rows) {
                    Text("本站此前综合单价 ¥"+digits(ref,3)+"/kWh").font(.caption)
                    if let paid=bill.Cost, let kwh=bill.billingEnergy(useAdded:false),paid/kwh>ref*1.25 {
                        Label("本次单价高于历史均价 25% 以上",systemImage:"exclamationmark.triangle").foregroundStyle(.orange).font(.caption)
                    }
                }
                if garage.enabled("chargeCharts") {
                    NavigationLink("功率曲线") {
                        ChargePlot(query: query, bill: bill)
                    }
                }
                if garage.enabled("ledger") {
                    if bill.Manual {
                        Button("编辑补录"){editing=Expense(Day:String(bill.Date.prefix(10)),Category:"充电",Session:bill.ID,Amount:bill.Cost ?? 0,Extras:bill.Extras)}
                        Button("撤销补录", role: .destructive) {
                            deleting = Expense(recordID: "charge-\(bill.ID)", Day: garage.period.to, Category: "删除")
                        }
                    } else if bill.Cost == nil {
                        Button("补录电费") {
                            editing = Expense(Day: String(bill.Date.prefix(10)), Category: "充电", Session: bill.ID)
                        }
                    }
                }
            } header: { Text(bill.Date) }
        }
        if !rows.isEmpty && garage.enabled("csv") {
            CSVShare(title: "充电明细", rows: [["结束时间","地点","充入 kWh","费用","峰值 kW"]] + rows.map {
                [$0.Date, $0.Station, digits($0.Added, 2), digits($0.Cost, 2), digits($0.Peak)]
            })
        }
    }

    @ViewBuilder private func stations(_ rows: [Finance.Station]) -> some View {
        if !rows.isEmpty { EnergyRank(rows:result?.Bills ?? []) }
        if rows.isEmpty { EmptyState(text: garage.enabled("stations") ? "暂无可展示的充电站" : "充电站统计已关闭") }
        ForEach(rows, id: \.Key) { station in
            VStack(alignment: .leading, spacing: 9) {
                HStack {
                    Text(station.Name).font(.headline)
                    Spacer()
                    Button {
                        Task {
                            await save(Expense(recordID: station.Key, Day: garage.period.to, Category: station.Star ? "取消收藏" : "收藏"))
                        }
                    } label: { Image(systemName: station.Star ? "star.fill" : "star").foregroundStyle(.orange) }
                        .buttonStyle(.borderless).accessibilityLabel(station.Star ? "取消收藏" : "收藏")
                }
                HStack {
                    Metric(label: "\(station.Count) 次充电", value: digits(station.KWh), unit: "kWh")
                    Metric(label: "峰值", value: digits(station.Peak), unit: "kW")
                    Metric(label: "已记费用", value: station.Priced == 0 ? "—" : digits(station.Cost, 2), unit: "元")
                }
            }
        }
        if !rows.isEmpty && garage.enabled("csv") {
            CSVShare(title: "充电站", rows: [["地点","次数","充入 kWh","费用"]] + rows.map {
                [$0.Name, String($0.Count), digits($0.KWh), digits($0.Cost, 2)]
            })
        }
    }

    private func fetch() async {
        message = nil
        result = nil
        guard let client = garage.client, garage.period.valid, garage.selected > 0 else { loading = false; return }
        let current = key
        loading = true
        defer { if key == current { loading = false } }
        do {
            let response: Finance = try await client.read("finance", query)
            if !Task.isCancelled && current == key { result = response }
        } catch { if !Task.isCancelled && current == key { message = error.localizedDescription } }
    }

    private func save(_ item: Expense) async {
        guard let client = garage.client, !saving else { return }
        saving = true
        message = nil
        defer { saving = false }
        let current = key
        do {
            let response: Finance = try await client.read("finance", query, body: JSONEncoder().encode(item))
            if key == current { result = response }
        } catch { message = error.localizedDescription + " 请先刷新核对明细，避免重复记账。" }
        editing = nil
    }
}

struct ExpenseEditor: View {
    @State var entry: Expense
    let bill: Finance.Bill?
    var history:[Finance.Bill] = []
    let save: (Expense) async -> Void
    @EnvironmentObject var garage:Garage
    @State private var service=""
    @State private var parking=""
    @State private var discount=""
    @State private var byRate = false
    @State private var rate = ""
    @State private var useAdded = false
    @State private var amount = ""
    @State private var date = Date()
    @State private var saving = false
    @Environment(\.dismiss) private var dismiss
    private func fee(_ value:String)->Double? { value.isEmpty ? 0:ChargeCost.total(value) }
    private var number:Double? {
        guard let base,let a=fee(service),let b=fee(parking),let c=fee(discount) else{return nil}
        return ((base+a+b-c)*100).rounded()/100
    }
    private var base: Double? {
        if entry.Session == 0 { return Double(amount.replacingOccurrences(of: ",", with: ".")) }
        guard let bill else { return nil }
        if byRate {
            guard let kWh = bill.billingEnergy(useAdded: useAdded) else { return nil }
            return ChargeCost.total(rate, kWh: kWh)
        }
        return ChargeCost.total(amount)
    }

    @ViewBuilder private func chargeFields(_ bill: Finance.Bill) -> some View {
        Section {
            Label(bill.Station, systemImage: "bolt.fill").font(.headline)
            Text(bill.Date).font(.subheadline).foregroundStyle(.secondary)
        }
        Section {
            if let energy = bill.billingEnergy(useAdded: useAdded) {
                Picker("录入方式", selection: $byRate) {
                    Text("总金额").tag(false)
                    Text("每 kWh 单价").tag(true)
                }.pickerStyle(.segmented)
                if byRate {
                    if let used = bill.Used, used > 0, let added = bill.Added, added > 0 {
                        Picker("计费电量", selection: $useAdded) {
                            Text("用电量 · \(used.formatted()) kWh").tag(false)
                            Text("充入量 · \(added.formatted()) kWh").tag(true)
                        }
                    } else {
                        LabeledContent((bill.Used ?? 0) > 0 ? "用电量" : "充入量", value: "\(energy.formatted()) kWh")
                    }
                }
            } else {
                Text("没有可用的电量数据，请直接填写总金额。").font(.footnote).foregroundStyle(.secondary)
            }
            LabeledContent(byRate ? "单价" : "总金额") {
                TextField(byRate ? "0.0000" : "0.00", text: byRate ? $rate : $amount)
                    .multilineTextAlignment(.trailing).keyboardType(.decimalPad)
                    .accessibilityLabel(byRate ? "单价，元每千瓦时" : "总金额，元")
                Text(byRate ? "元/kWh" : "元").fixedSize()
            }
            if !(byRate ? rate : amount).isEmpty && number == nil {
                Text(byRate ? "请检查单价和合计金额，单价最多 6 位小数。" : "请填写非负金额，最多 2 位小数。")
                    .font(.footnote).foregroundStyle(.orange)
            }
            if let ref=EnergyRank.reference(bill,from:history) {
                Button("采用本站历史综合单价 ¥"+digits(ref,4)+"/kWh"){
                    rate=digits(ref,4);byRate=true;useAdded=(bill.Used ?? 0)<=0
                    service="";parking="";discount=""
                }
            }
            if let estimate=bill.Estimate {
                Button("采用家充分时估算 ¥"+digits(estimate,2)){byRate=false;amount=digits(estimate,2)}
            }
            if garage.enabled("mobile") {
                TextField("服务费（元，可选）",text:$service).keyboardType(.decimalPad)
                TextField("停车费（元，可选）",text:$parking).keyboardType(.decimalPad)
                TextField("优惠金额（元，可选）",text:$discount).keyboardType(.decimalPad)
                Text("合计 = 电费 + 服务费 + 停车费 − 优惠。填写实付总金额时请留空附加项。").font(.caption).foregroundStyle(.secondary)
            }
            LabeledContent("入账合计") {
                Text(number.map { "¥" + digits($0, 2) } ?? "—")
                    .font(.title2.bold()).monospacedDigit().foregroundStyle(.tint)
            }
        }
    }

    var body: some View {
        NavigationStack {
            Form {
                if entry.Session == 0 {
                    if entry.Interval != nil {
                        Picker("周期",selection:$entry.Interval){Text("每月").tag(Optional(1));Text("每年").tag(Optional(12))}
                        Text("从所选日期开始自动入账，请选今天或以后。月底没有对应日期时取当月最后一天。").font(.caption)
                    }
                    Picker("分类", selection: $entry.Category) {
                        ForEach(["停车","保险","洗车","高速","保养","车贷","其他"]+(entry.Interval==nil && entry.Trip==nil ? ["预算"]:[]), id: \.self) { Text($0) }
                    }
                    DatePicker("日期", selection: $date, displayedComponents: .date)
                    TextField("说明（可选）", text: $entry.Note)
                    TextField("金额（元）", text: $amount).keyboardType(.decimalPad)
                } else if let bill {
                    chargeFields(bill)
                } else {
                    Text("充电记录已变更，请刷新后重试。")
                }
                Text("仅写入消息服务的本地账本，不修改 TeslaMate。").font(.footnote).foregroundStyle(.secondary)
            }.navigationTitle(entry.Session == 0 ? "记一笔" : "补录电费").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("保存") {
                        guard let number else { return }
                        entry.Day = Period.formatter().string(from: date)
                        entry.Amount = number
                        if let bill,entry.Session>0 {
                            let raw=byRate ? rate.trimmingCharacters(in:.whitespaces).replacingOccurrences(of:",",with:"."):""
                            let basis=byRate ? (useAdded || (bill.Used ?? 0)<=0 ? "Added":"Used"):""
                            entry.Extras=Fees(Service:fee(service) ?? 0,Parking:fee(parking) ?? 0,Discount:fee(discount) ?? 0,Basis:basis,Rate:raw)
                            if byRate {garage.store("rate",raw);garage.store(bill.rateKey,raw)}
                        }
                        saving = true
                        Task { await save(entry); saving = false }
                    }.disabled(number == nil || !(0..<1e9).contains(number ?? -1))
                }
            }.disabled(saving)
        }
        .interactiveDismissDisabled(saving)
        .onAppear {
            date = Period.formatter().date(from: entry.Day) ?? Date()
            if let bill,entry.Session>0 {
                rate=garage.local(bill.rateKey,garage.local("rate",""))
                if let f=entry.Extras {
                    amount=digits(entry.Amount-f.Service-f.Parking+f.Discount,2)
                    if !f.Rate.isEmpty { rate=f.Rate;byRate=true;useAdded=f.Basis=="Added" }
                    service=digits(f.Service,2);parking=digits(f.Parking,2);discount=digits(f.Discount,2)
                } else if bill.Manual {amount=digits(entry.Amount,2)}
            } else if entry.Amount>0 {amount=digits(entry.Amount,2)}
        }
    }
}

struct ChargePlot: View {
    let query: [String:String]
    let bill: Finance.Bill
    var body: some View {
        Remote(key: String(bill.ID)) { client -> [Double] in
            var q = query
            q["session"] = String(bill.ID)
            return try await client.read("dashboard", q)
        } content: { values in
            Panel {
                SectionTitle(title: "充电功率", detail: bill.Date)
                SeriesChart(numbers: values.map { Optional($0) }, labels: values.indices.map { "#\($0 + 1)" }, unit: "kW")
            }.padding()
        }.navigationTitle("充电曲线")
    }
}
